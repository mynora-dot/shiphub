package storage

import (
	"bytes"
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
	deliveryHealth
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
			WithUseCName(cname).WithRetryMaxAttempts(3).
			WithConnectTimeout(10 * time.Second).WithReadWriteTimeout(time.Minute)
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
	// Staged artifacts are seekable. The SDK reads independent file sections
	// and can retry a single part without buffering or resending the whole file.
	if file, ok := body.(interface {
		io.ReaderAt
		io.Seeker
	}); ok && size >= 16*config.MiB {
		offset, err := file.Seek(0, io.SeekCurrent)
		if err != nil || oss.GetReaderLen(body) != size {
			return fmt.Errorf("storage %s: invalid upload source or size", a.name)
		}
		req.Body, req.ContentLength = nil, nil
		return a.uploadParts(ctx, req, io.NewSectionReader(file, offset, size))
	}
	_, err = a.client.PutObject(ctx, req)
	if err != nil {
		return fmt.Errorf("storage %s: PutObject failed: %w", a.name, transferError(ctx, err))
	}
	return nil
}

func (a *AliOSS) uploadParts(ctx context.Context, req *oss.PutObjectRequest, body io.Reader) error {
	uploader := oss.NewUploader(a.client, func(opts *oss.UploaderOptions) {
		opts.PartSize = 8 * config.MiB
		opts.ParallelNum = 2
		opts.LeavePartsOnError = true // Abort below, even if the job deadline expired.
	})
	_, err := uploader.UploadFrom(ctx, req, body)
	if err == nil {
		return nil
	}
	failure := fmt.Errorf("storage %s: multipart upload failed: %w", a.name, transferError(ctx, err))
	var upload *oss.UploadError
	if errors.As(err, &upload) && upload.UploadId != "" {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, abortErr := a.client.AbortMultipartUpload(cleanup, &oss.AbortMultipartUploadRequest{
			Bucket: req.Bucket, Key: req.Key, UploadId: &upload.UploadId,
		})
		if abortErr != nil {
			return errors.Join(failure, fmt.Errorf("abort multipart upload failed: %w", transferError(cleanup, abortErr)))
		}
	}
	return failure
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

func (a *AliOSS) OpenObject(ctx context.Context, key string) (io.ReadCloser, error) {
	k, err := a.key(key)
	if err != nil {
		return nil, err
	}
	obj, err := a.client.GetObject(ctx, &oss.GetObjectRequest{Bucket: &a.bucket, Key: k})
	if err != nil {
		return nil, transferError(ctx, err)
	}
	return obj.Body, nil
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
		return fmt.Errorf("storage %s: DeleteObject failed: %w", a.name, transferError(ctx, err))
	}
	return nil
}

func (a *AliOSS) HealthCheck(ctx context.Context) (time.Duration, error) { return remoteProbe(ctx, a) }

// A single final part can be small. Exercise the real multipart permissions
// without uploading a large test file on every probe.
func (a *AliOSS) probeMultipart(ctx context.Context, key string, payload []byte) (failure error) {
	k, err := a.key(key)
	if err != nil {
		return err
	}
	init, err := a.client.InitiateMultipartUpload(ctx, &oss.InitiateMultipartUploadRequest{Bucket: &a.bucket, Key: k})
	if err != nil {
		return fmt.Errorf("initiate multipart upload: %w", transferError(ctx, err))
	}
	if init.UploadId == nil || *init.UploadId == "" {
		return errors.New("missing multipart upload ID")
	}
	defer func() {
		if failure == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, e := a.client.AbortMultipartUpload(cleanup, &oss.AbortMultipartUploadRequest{Bucket: &a.bucket, Key: k, UploadId: init.UploadId})
		if e != nil {
			failure = errors.Join(failure, fmt.Errorf("abort multipart upload: %w", transferError(cleanup, e)))
		}
	}()
	n := int64(len(payload))
	part, err := a.client.UploadPart(ctx, &oss.UploadPartRequest{Bucket: &a.bucket, Key: k, UploadId: init.UploadId, PartNumber: 1, ContentLength: &n, Body: bytes.NewReader(payload)})
	if err != nil {
		return fmt.Errorf("upload part: %w", transferError(ctx, err))
	}
	if part.ETag == nil || *part.ETag == "" {
		return errors.New("missing multipart ETag")
	}
	_, err = a.client.CompleteMultipartUpload(ctx, &oss.CompleteMultipartUploadRequest{
		Bucket: &a.bucket, Key: k, UploadId: init.UploadId,
		CompleteMultipartUpload: &oss.CompleteMultipartUpload{Parts: []oss.UploadPart{{PartNumber: 1, ETag: part.ETag}}},
	})
	if err != nil {
		return fmt.Errorf("complete multipart upload: %w", transferError(ctx, err))
	}
	return nil
}

func (a *AliOSS) cdnProbeSigner() (*cdnSigner, string) { return a.cdn, a.prefix }
