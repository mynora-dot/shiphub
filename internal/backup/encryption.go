package backup

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"

	"golang.org/x/crypto/pbkdf2"
)

const magic = "SHIPHUB-BACKUP\x01"
const chunkSize = 64 << 10
const saltSize = 16
const noncePrefixSize = 8

var ErrInvalidArchive = errors.New("invalid or unauthenticated ShipHub backup")
var ErrPassphrase = errors.New("BACKUP_PASSPHRASE must contain at least 16 bytes")

type cipherState struct {
	aead   cipher.AEAD
	header []byte
	index  uint32
}

func state(header []byte, secret string) (cipherState, error) {
	if len(secret) < 16 {
		return cipherState{}, ErrPassphrase
	}
	key := pbkdf2.Key([]byte(secret), header[len(magic):len(magic)+saltSize], 600000, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return cipherState{}, err
	}
	aead, err := cipher.NewGCM(block)
	return cipherState{aead: aead, header: header}, err
}

func (s *cipherState) record(size [4]byte) (nonce [12]byte, aad []byte, err error) {
	if s.index == ^uint32(0) {
		return nonce, nil, ErrInvalidArchive
	}
	copy(nonce[:noncePrefixSize], s.header[len(magic)+saltSize:])
	binary.BigEndian.PutUint32(nonce[noncePrefixSize:], s.index)
	s.index++
	return nonce, append(append([]byte(nil), s.header...), size[:]...), nil
}

type encryptWriter struct {
	cipherState
	dst io.Writer
	buf []byte
}

func startEncryption(dst io.Writer, secret string) (*encryptWriter, error) {
	header := make([]byte, len(magic)+saltSize+noncePrefixSize)
	copy(header, magic)
	if _, err := rand.Read(header[len(magic):]); err != nil {
		return nil, err
	}
	state, err := state(header, secret)
	if err != nil {
		return nil, err
	}
	if _, err := dst.Write(header); err != nil {
		return nil, err
	}
	return &encryptWriter{cipherState: state, dst: dst, buf: make([]byte, 0, chunkSize)}, nil
}

func (w *encryptWriter) Write(p []byte) (int, error) {
	var written int
	for len(p) > 0 {
		n := min(chunkSize-len(w.buf), len(p))
		w.buf = append(w.buf, p[:n]...)
		written += n
		p = p[n:]
		if len(w.buf) == chunkSize {
			if err := w.flush(w.buf); err != nil {
				return written, err
			}
			w.buf = w.buf[:0]
		}
	}
	return written, nil
}

func (w *encryptWriter) flush(body []byte) error {
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(body)))
	nonce, aad, err := w.record(size)
	if err != nil {
		return err
	}
	if _, err := w.dst.Write(size[:]); err != nil {
		return err
	}
	_, err = w.dst.Write(w.aead.Seal(nil, nonce[:], body, aad))
	return err
}

func (w *encryptWriter) Close() error {
	if len(w.buf) > 0 {
		if err := w.flush(w.buf); err != nil {
			return err
		}
	}
	return w.flush(nil) // Authenticate the end of the stream.
}

func decrypt(dst io.Writer, src io.Reader, secret string) error {
	header := make([]byte, len(magic)+saltSize+noncePrefixSize)
	if _, err := io.ReadFull(src, header); err != nil || !bytes.Equal(header[:len(magic)], []byte(magic)) {
		return ErrInvalidArchive
	}
	state, err := state(header, secret)
	if err != nil {
		return err
	}
	scratch := make([]byte, chunkSize+state.aead.Overhead())
	for {
		var size [4]byte
		if _, err := io.ReadFull(src, size[:]); err != nil {
			return ErrInvalidArchive
		}
		n := int(binary.BigEndian.Uint32(size[:]))
		if n < 0 || n > chunkSize {
			return ErrInvalidArchive
		}
		nonce, aad, err := state.record(size)
		if err != nil {
			return err
		}
		ct := scratch[:n+state.aead.Overhead()]
		if _, err := io.ReadFull(src, ct); err != nil {
			return ErrInvalidArchive
		}
		pt, err := state.aead.Open(ct[:0], nonce[:], ct, aad)
		if err != nil {
			return ErrInvalidArchive
		}
		if n == 0 {
			if _, err := io.ReadFull(src, scratch[:1]); err != io.EOF {
				return ErrInvalidArchive
			}
			return nil
		}
		if _, err := dst.Write(pt); err != nil {
			return err
		}
	}
}
