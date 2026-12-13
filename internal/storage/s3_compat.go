package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"shiphub/internal/config"
)

type S3 struct {
	name, kind, bucket, prefix string
	client                     *s3.Client
	signer                     *s3.PresignClient
	ttl                        time.Duration
	delivery                   *url.URL
}

func newS3(name string, cfg config.Provider, resolve CredentialResolver) (*S3, error) {
	id, secret, session, err := credentialsFor(name, cfg, resolve)
	if err != nil {
		return nil, err
	}
	client := func(endpoint string, pathStyle bool) *s3.Client {
		return s3.New(s3.Options{
			Region: cfg.Region, BaseEndpoint: aws.String(endpoint), UsePathStyle: pathStyle,
			Credentials:                credentials.NewStaticCredentialsProvider(id, secret, session),
			RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
			ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
			RetryMaxAttempts:           3,
		})
	}
	pathStyle := cfg.Type == "s3" || cfg.Type == "cloudflare-r2"
	origin := client(cfg.Endpoint, pathStyle)
	signing := origin
	var delivery *url.URL
	if cfg.Domain != "" {
		if cfg.Type == "cloudflare-r2" {
			delivery, err = url.Parse(cfg.Domain)
			if err != nil || (delivery.Path != "" && delivery.Path != "/") {
				return nil, fmt.Errorf("storage_providers.%s.domain: expected an origin URL with no path", name)
			}
		} else {
			// The delivery gateway must preserve its signed Host and bucket path.
			signing = client(cfg.Domain, true)
		}
	}
	return &S3{
		name: name, kind: cfg.Type, bucket: cfg.Bucket, prefix: strings.Trim(cfg.Prefix, "/"),
		client: origin, signer: s3.NewPresignClient(signing), ttl: cfg.TTL(), delivery: delivery,
	}, nil
}

func (s *S3) Name() string   { return s.name }
func (s *S3) Type() string   { return s.kind }
func (s *S3) IsRemote() bool { return true }

func (s *S3) object(key string) (*string, error) {
	if !ValidKey(key) {
		return nil, errors.New("invalid object key")
	}
	if s.prefix != "" {
		key = s.prefix + "/" + key
	}
	return aws.String(key), nil
}

func (s *S3) PutObject(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	name, err := s.object(key)
	if err != nil {
		return err
	}
	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &s.bucket, Key: name,
		Body: body, ContentLength: aws.Int64(size), ContentType: aws.String(contentType)})
	if err != nil {
		return fmt.Errorf("storage %s: PutObject failed", s.name)
	}
	return nil
}

func (s *S3) StatObject(ctx context.Context, key string) (*ObjectMeta, error) {
	name, err := s.object(key)
	if err != nil {
		return nil, err
	}
	meta, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: name})
	if err != nil {
		return nil, fmt.Errorf("storage %s: HeadObject failed", s.name)
	}
	return &ObjectMeta{Key: key, SizeBytes: aws.ToInt64(meta.ContentLength), ContentType: aws.ToString(meta.ContentType), ETag: aws.ToString(meta.ETag)}, nil
}

func (s *S3) PresignGetURL(ctx context.Context, key, filename string, ttl time.Duration) (string, error) {
	name, err := s.object(key)
	if err != nil {
		return "", err
	}
	if ttl <= 0 || ttl > s.ttl {
		ttl = s.ttl
	}
	in := &s3.GetObjectInput{Bucket: &s.bucket, Key: name}
	if filename != "" {
		in.ResponseContentDisposition = aws.String(Disposition(filename))
	}
	signed, err := s.signer.PresignGetObject(ctx, in, func(opt *s3.PresignOptions) { opt.Expires = ttl })
	if err != nil {
		return "", fmt.Errorf("storage %s: signing failed", s.name)
	}
	if s.delivery == nil {
		return signed.URL, nil
	}
	// The R2 Worker forwards this signed URI to the S3 API origin.
	location, err := url.Parse(signed.URL)
	if err != nil {
		return "", errors.New("invalid R2 signature URL")
	}
	location.Scheme, location.Host = s.delivery.Scheme, s.delivery.Host
	return location.String(), nil
}

func (s *S3) DeleteObject(ctx context.Context, key string) error {
	name, err := s.object(key)
	if err != nil {
		return err
	}
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: name}); err != nil {
		return fmt.Errorf("storage %s: DeleteObject failed", s.name)
	}
	return nil
}

func (s *S3) HealthCheck(ctx context.Context) (time.Duration, error) { return remoteProbe(ctx, s) }

func remoteProbe(ctx context.Context, provider StorageProvider) (elapsed time.Duration, result error) {
	start := time.Now()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, err
	}
	key := "probe/" + hex.EncodeToString(nonce[:])
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		result = errors.Join(result, provider.DeleteObject(cleanup, key))
		elapsed = time.Since(start)
	}()
	payload := []byte("shiphub probe\n")
	if err := provider.PutObject(ctx, key, bytes.NewReader(payload), int64(len(payload)), "text/plain"); err != nil {
		return 0, err
	}
	signed, err := provider.PresignGetURL(ctx, key, "", time.Minute)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed, nil)
	if err != nil {
		return 0, errors.New("invalid probe URL")
	}
	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, errors.New("signed probe GET failed")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(body, payload) {
		return 0, fmt.Errorf("signed probe GET failed (HTTP %d or invalid body)", resp.StatusCode)
	}
	return 0, nil
}
