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
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"shiphub/internal/config"
)

type S3 struct {
	deliveryHealth
	name, kind, bucket, prefix string
	client                     *s3.Client
	signer                     *s3.PresignClient
	cdn                        *cdnSigner
	ttl                        time.Duration
	delivery                   *url.URL
}

func newS3(name string, cfg config.Provider, resolve CredentialResolver, resolveCDN CDNKeyResolver) (*S3, error) {
	id, secret, session, err := credentialsFor(name, cfg, resolve)
	if err != nil {
		return nil, err
	}
	cdn, err := newCDNSigner(name, cfg, resolveCDN)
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
	if cfg.Domain != "" && !cdn.enabled() {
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
		client: origin, signer: s3.NewPresignClient(signing), cdn: cdn, ttl: cfg.TTL(), delivery: delivery,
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
	input := &s3.PutObjectInput{
		Bucket: &s.bucket, Key: name, Body: body,
		ContentLength: aws.Int64(size), ContentType: aws.String(contentType),
	}
	if !strings.HasPrefix(key, "probe/") {
		input.ContentDisposition = aws.String(Disposition(path.Base(key)))
		input.CacheControl = aws.String("public, max-age=31536000, immutable")
	}
	if file, ok := body.(interface {
		io.ReaderAt
		io.Seeker
	}); ok && size >= 16*config.MiB {
		offset, err := file.Seek(0, io.SeekCurrent)
		if err != nil || offset < 0 || size > 1<<53 {
			return fmt.Errorf("storage %s: invalid upload source or size", s.name)
		}
		return s.uploadParts(ctx, input, io.NewSectionReader(file, offset, size), size)
	}
	_, err = s.client.PutObject(ctx, input)
	if err != nil {
		return fmt.Errorf("storage %s: PutObject failed: %w", s.name, transferError(ctx, err))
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

func (s *S3) OpenObject(ctx context.Context, key string) (io.ReadCloser, error) {
	k, err := s.object(key)
	if err != nil {
		return nil, err
	}
	obj, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: k})
	if err != nil {
		return nil, transferError(ctx, err)
	}
	return obj.Body, nil
}

func (s *S3) PresignGetURL(ctx context.Context, key, filename string, ttl time.Duration) (string, error) {
	name, err := s.object(key)
	if err != nil {
		return "", err
	}
	if ttl <= 0 || ttl > s.ttl {
		ttl = s.ttl
	}
	if s.cdn.enabled() {
		return s.cdn.sign(*name, ttl, time.Now())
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
		return fmt.Errorf("storage %s: DeleteObject failed: %w", s.name, transferError(ctx, err))
	}
	return nil
}

func (s *S3) HealthCheck(ctx context.Context) (time.Duration, error) { return remoteProbe(ctx, s) }

func (s *S3) probeMultipart(ctx context.Context, key string, payload []byte) error {
	k, err := s.object(key)
	if err != nil {
		return err
	}
	return s.uploadParts(ctx, &s3.PutObjectInput{Bucket: &s.bucket, Key: k, ContentType: aws.String("text/plain")}, bytes.NewReader(payload), int64(len(payload)))
}

func (s *S3) cdnProbeSigner() (*cdnSigner, string) { return s.cdn, s.prefix }

type cdnProbeProvider interface {
	cdnProbeSigner() (*cdnSigner, string)
}

func remoteProbe(ctx context.Context, provider StorageProvider) (elapsed time.Duration, result error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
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
	status, body, err := probeGET(ctx, signed, "")
	if delivery, ok := provider.(interface{ recordRead(bool) }); ok && ctx.Err() == nil {
		delivery.recordRead(err == nil && status == http.StatusOK && bytes.Equal(body, payload))
	}
	if err != nil {
		return 0, fmt.Errorf("signed probe GET failed: %w", err)
	}
	if status != http.StatusOK {
		return 0, fmt.Errorf("signed probe GET failed: HTTP %d", status)
	}
	if !bytes.Equal(body, payload) {
		return 0, errors.New("signed probe GET failed: invalid body")
	}
	if cp, ok := provider.(cdnProbeProvider); ok {
		if cdn, prefix := cp.cdnProbeSigner(); cdn.enabled() {
			// Verify HTTP Range (resume download) support on CDN.
			status, rangeBody, err := probeGET(ctx, signed, "bytes=0-6")
			if err != nil {
				return 0, fmt.Errorf("CDN Range probe failed: %w", err)
			}
			if status != http.StatusPartialContent || !bytes.Equal(rangeBody, payload[:7]) {
				return 0, fmt.Errorf("CDN Range probe failed: expected HTTP 206 with 7 matching bytes, got HTTP %d", status)
			}
			// Verify unsigned URL is rejected when CDN edge auth is enabled.
			if cdn.requiresAuth() {
				fullKey := key
				if prefix != "" {
					fullKey = prefix + "/" + key
				}
				status, _, err := probeGET(ctx, cdn.unsignedURL(fullKey), "")
				if err != nil {
					return 0, fmt.Errorf("CDN unsigned security probe failed: %w", err)
				}
				if status >= 200 && status < 300 {
					return 0, fmt.Errorf("CDN security warning: unsigned URL returned HTTP %d; enable URL auth and private bucket origin in CDN console", status)
				}
				if status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusNotFound {
					return 0, fmt.Errorf("CDN unsigned security probe inconclusive: HTTP %d", status)
				}
			}
		}
	}
	if p, ok := provider.(interface {
		probeMultipart(context.Context, string, []byte) error
	}); ok {
		if err := p.probeMultipart(ctx, key, payload); err != nil {
			return 0, fmt.Errorf("multipart probe failed: %w", err)
		}
	}
	return 0, nil
}

// Retry the read, never the whole probe. All attempts use the same temporary
// object and signature, and the caller's deadline still bounds the full check.
func probeGET(ctx context.Context, address, byteRange string) (int, []byte, error) {
	client := &http.Client{
		Timeout:       12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return 0, nil, errors.New("invalid probe URL")
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		resp, err := client.Do(req)
		if err == nil {
			status := resp.StatusCode
			var body []byte
			if status == http.StatusOK || status == http.StatusPartialContent {
				body, err = io.ReadAll(io.LimitReader(resp.Body, 256))
			}
			resp.Body.Close()
			transient := status == http.StatusRequestTimeout || status >= 500
			if err == nil && (attempt > 0 || !transient) {
				return status, body, nil
			}
		}
		if attempt > 0 || ctx.Err() != nil {
			return 0, nil, transferError(ctx, err)
		}
		select {
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
