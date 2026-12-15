package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	"shiphub/internal/config"
)

type AliOSS struct {
	name, bucket, prefix string
	client, signer       *oss.Client
	cdn                  *cdnSigner
	ttl                  time.Duration
}

func newAliOSS(name string, cfg config.Provider, resolve CredentialResolver, resolveCDN CDNKeyResolver) (*AliOSS, error) {
	id, secret, session, err := credentialsFor(name, cfg, resolve)
	if err != nil {
		return nil, err
	}
	cdn, err := newCDNSigner(name, cfg, resolveCDN)
	if err != nil {
		return nil, err
	}
	makeClient := func(endpoint string, cname bool) *oss.Client {
		u, _ := url.Parse(endpoint)
		options := oss.LoadDefaultConfig().WithRegion(cfg.Region).WithEndpoint(endpoint).
			WithCredentialsProvider(credentials.NewStaticCredentialsProvider(id, secret, session)).
			WithUseCName(cname).WithRetryMaxAttempts(3)
		if !cname && u != nil && (net.ParseIP(u.Hostname()) != nil || u.Hostname() == "localhost") {
			options.WithUsePathStyle(true)
		}
		return oss.NewClient(options)
	}
	client := makeClient(cfg.Endpoint, false)
	signer := client
	if cfg.Domain != "" && !cdn.enabled() {
		signer = makeClient(cfg.Domain, true)
	}
	return &AliOSS{name: name, bucket: cfg.Bucket, prefix: strings.Trim(cfg.Prefix, "/"),
		client: client, signer: signer, cdn: cdn, ttl: cfg.TTL()}, nil
}

func (a *AliOSS) Name() string   { return a.name }
func (a *AliOSS) Type() string   { return "aliyun-oss" }
func (a *AliOSS) IsRemote() bool { return true }

func (a *AliOSS) key(key string) (*string, error) {
	if !ValidKey(key) {
		return nil, errors.New("invalid object key")
	}
	if a.prefix != "" {
		key = a.prefix + "/" + key
	}
	return &key, nil
}

func (a *AliOSS) PutObject(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	k, err := a.key(key)
	if err != nil {
		return err
	}
	req := &oss.PutObjectRequest{
		Bucket: &a.bucket, Key: k, ContentLength: &size, ContentType: &contentType, Body: body,
	}
	if !strings.HasPrefix(key, "probe/") {
		disp := Disposition(path.Base(key))
		cc := "public, max-age=31536000, immutable"
		req.ContentDisposition = &disp
		req.CacheControl = &cc
	}
	_, err = a.client.PutObject(ctx, req)
	if err != nil {
		return fmt.Errorf("storage %s: PutObject failed", a.name)
	}
	return nil
}

func (a *AliOSS) StatObject(ctx context.Context, key string) (*ObjectMeta, error) {
	k, err := a.key(key)
	if err != nil {
		return nil, err
	}
	info, err := a.client.HeadObject(ctx, &oss.HeadObjectRequest{Bucket: &a.bucket, Key: k})
	if err != nil {
		return nil, fmt.Errorf("storage %s: HeadObject failed", a.name)
	}
	meta := ObjectMeta{Key: key, SizeBytes: info.ContentLength}
	if info.ContentType != nil {
		meta.ContentType = *info.ContentType
	}
	if info.ETag != nil {
		meta.ETag = *info.ETag
	}
	return &meta, nil
}

func (a *AliOSS) PresignGetURL(ctx context.Context, key, filename string, ttl time.Duration) (string, error) {
	k, err := a.key(key)
	if err != nil {
		return "", err
	}
	if ttl <= 0 || ttl > a.ttl {
		ttl = a.ttl
	}
	if a.cdn.enabled() {
		return a.cdn.sign(*k, ttl, time.Now())
	}
	req := &oss.GetObjectRequest{Bucket: &a.bucket, Key: k}
	if filename != "" {
		disposition := Disposition(filename)
		req.ResponseContentDisposition = &disposition
	}
	signed, err := a.signer.Presign(ctx, req, oss.PresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("storage %s: signing failed", a.name)
	}
	return signed.URL, nil
}

func (a *AliOSS) DeleteObject(ctx context.Context, key string) error {
	k, err := a.key(key)
	if err != nil {
		return err
	}
	if _, err := a.client.DeleteObject(ctx, &oss.DeleteObjectRequest{Bucket: &a.bucket, Key: k}); err != nil {
		return fmt.Errorf("storage %s: DeleteObject failed", a.name)
	}
	return nil
}

func (a *AliOSS) HealthCheck(ctx context.Context) (time.Duration, error) { return remoteProbe(ctx, a) }

func (a *AliOSS) cdnProbeSigner() (*cdnSigner, string) { return a.cdn, a.prefix }
