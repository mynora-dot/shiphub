package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"golang.org/x/sync/errgroup"
	"shiphub/internal/config"
)

// Independent, seekable sections let the SDK retry a part without replaying
// other bytes or buffering the file. Keep the completion list in part order.
func (s *S3) uploadParts(ctx context.Context, in *s3.PutObjectInput, file io.ReaderAt, size int64) (failure error) {
	partSize := max(8*config.MiB, (size+9999)/10000)
	if partSize > 5<<30 || size <= 0 {
		return errors.New("invalid multipart object size")
	}
	upload, err := s.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: in.Bucket, Key: in.Key, ContentType: in.ContentType, ContentDisposition: in.ContentDisposition, CacheControl: in.CacheControl,
	})
	if err != nil {
		return fmt.Errorf("storage %s: create multipart upload failed: %w", s.name, transferError(ctx, err))
	}
	if aws.ToString(upload.UploadId) == "" {
		return fmt.Errorf("storage %s: missing multipart upload ID", s.name)
	}
	defer func() {
		if failure == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, err := s.client.AbortMultipartUpload(cleanup, &s3.AbortMultipartUploadInput{
			Bucket: in.Bucket, Key: in.Key, UploadId: upload.UploadId,
		})
		if err != nil {
			failure = errors.Join(failure, fmt.Errorf("abort multipart upload failed: %w", transferError(cleanup, err)))
		}
	}()
	parts := make([]types.CompletedPart, (size+partSize-1)/partSize)
	group, partCtx := errgroup.WithContext(ctx)
	group.SetLimit(2)
	for i := range parts {
		if partCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			offset := int64(i) * partSize
			length := min(size-offset, partSize)
			number := aws.Int32(int32(i + 1))
			out, err := s.client.UploadPart(partCtx, &s3.UploadPartInput{
				Bucket: in.Bucket, Key: in.Key, UploadId: upload.UploadId, PartNumber: number,
				ContentLength: &length, Body: io.NewSectionReader(file, offset, length),
			})
			if err != nil {
				return fmt.Errorf("storage %s: upload part %d failed: %w", s.name, i+1, transferError(ctx, err))
			}
			if aws.ToString(out.ETag) == "" {
				return fmt.Errorf("storage %s: missing part %d ETag", s.name, i+1)
			}
			parts[i] = types.CompletedPart{ETag: out.ETag, PartNumber: number}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = s.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: in.Bucket, Key: in.Key, UploadId: upload.UploadId, MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil {
		return fmt.Errorf("storage %s: complete multipart upload failed: %w", s.name, transferError(ctx, err))
	}
	return nil
}
