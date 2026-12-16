package storage

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"time"
)

type Digests struct {
	SHA256 string
	SHA512 string // Electron expects base64.
}

// Stage never publishes partial bytes. Each retry reopens the source and uses
// a fresh temporary file, so responses from different revisions cannot mix.
func (l *Local) Stage(ctx context.Context, key string, size int64, expected string, open func(context.Context) (io.ReadCloser, error)) (Digests, error) {
	if size < 0 || size >= 1<<53 {
		return Digests{}, errors.New("invalid artifact size")
	}
	if f, hashes, err := l.OpenVerified(ctx, key, size, expected); err == nil {
		f.Close()
		return hashes, nil
	}
	for attempt := 1; ; attempt++ {
		if ctx.Err() != nil {
			return Digests{}, ctx.Err()
		}
		src, err := open(ctx)
		if err != nil {
			return Digests{}, err
		}
		var hashes Digests
		err = l.Write(key, func(dst io.Writer) error {
			var copyErr error
			hashes, copyErr = copyVerified(ctx, dst, src, size, expected)
			return copyErr
		})
		src.Close()
		var network net.Error
		if err == nil || attempt >= 3 || !(errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &network)) {
			return hashes, err
		}
		select {
		case <-ctx.Done():
			return Digests{}, ctx.Err()
		case <-time.After(time.Duration(attempt) * 100 * time.Millisecond):
		}
	}
}

type verifiedFile struct {
	info   os.FileInfo
	hashes Digests
}

// A job can expire after downloading a complete file but before saving the
// release. Recheck the revision-specific cache before retrying the upload.
func (l *Local) OpenVerified(ctx context.Context, key string, size int64, expected string) (*os.File, Digests, error) {
	f, info, err := l.Open(key)
	if err != nil {
		return nil, Digests{}, err
	}
	if info.Size() != size {
		f.Close()
		return nil, Digests{}, errors.New("artifact size mismatch")
	}
	// Range requests for an unchanged local file should not rehash the entire
	// installer. ShipHub only writes files by atomic replacement.
	l.mu.Lock()
	prior, ok := l.verified[key]
	l.mu.Unlock()
	if ok && expected != "" && prior.hashes.SHA256 == expected && prior.info.Size() == size &&
		prior.info.ModTime().Equal(info.ModTime()) && os.SameFile(prior.info, info) {
		return f, prior.hashes, nil
	}
	hashes, err := copyVerified(ctx, io.Discard, f, size, expected)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, Digests{}, err
	}
	l.mu.Lock()
	if l.verified == nil || len(l.verified) >= 2048 {
		l.verified = make(map[string]verifiedFile)
	}
	l.verified[key] = verifiedFile{info, hashes}
	l.mu.Unlock()
	return f, hashes, nil
}

func copyVerified(ctx context.Context, dst io.Writer, src io.Reader, size int64, expected string) (Digests, error) {
	h256, h512 := sha256.New(), sha512.New()
	n, err := io.CopyBuffer(io.MultiWriter(dst, h256, h512), io.LimitReader(ContextReader{ctx, src}, size+1), make([]byte, 64<<10))
	if err != nil {
		return Digests{}, err
	}
	if n < size {
		return Digests{}, io.ErrUnexpectedEOF
	}
	if n > size {
		return Digests{}, errors.New("artifact size mismatch")
	}
	result := Digests{
		SHA256: hex.EncodeToString(h256.Sum(nil)),
		SHA512: base64.StdEncoding.EncodeToString(h512.Sum(nil)),
	}
	if expected != "" && result.SHA256 != expected {
		return Digests{}, errors.New("artifact SHA-256 mismatch")
	}
	return result, nil
}
