package storage

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
)

type Digests struct {
	SHA256 string
	SHA512 string // Electron expects base64.
}

func Receive(ctx context.Context, local *Local, key string, src io.Reader, size int64, expected string, mirror io.Writer) (Digests, error) {
	var result Digests
	if size < 0 || size >= 1<<53 {
		return result, errors.New("invalid artifact size")
	}
	err := local.Write(key, func(dst io.Writer) error {
		h256, h512 := sha256.New(), sha512.New()
		dest := io.MultiWriter(dst, h256, h512)
		if mirror != nil {
			dest = io.MultiWriter(dest, mirror)
		}
		n, err := io.CopyBuffer(dest, io.LimitReader(ContextReader{ctx, src}, size+1), make([]byte, 64<<10))
		if err != nil {
			return err
		}
		if n != size {
			return errors.New("artifact size mismatch")
		}
		result = Digests{
			SHA256: hex.EncodeToString(h256.Sum(nil)),
			SHA512: base64.StdEncoding.EncodeToString(h512.Sum(nil)),
		}
		if expected != "" && result.SHA256 != expected {
			return errors.New("artifact SHA-256 mismatch")
		}
		return nil
	})
	return result, err
}
