package backup

import (
	"bytes"
	"errors"
	"testing"
)

func TestArchiveAuthenticatesEveryChunkAndEnd(t *testing.T) {
	const pass = "test backup passphrase"
	plain := bytes.Repeat([]byte("test payload\n"), 10000)
	var encrypted bytes.Buffer
	writer, err := startEncryption(&encrypted, pass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var restored bytes.Buffer
	if err := decrypt(&restored, bytes.NewReader(encrypted.Bytes()), pass); err != nil || !bytes.Equal(plain, restored.Bytes()) {
		t.Fatalf("round trip failed: %v", err)
	}
	corrupt := bytes.Clone(encrypted.Bytes())
	corrupt[5000] ^= 1
	for _, body := range [][]byte{corrupt, encrypted.Bytes()[:encrypted.Len()-1], append(bytes.Clone(encrypted.Bytes()), 'x')} {
		if err := decrypt(&bytes.Buffer{}, bytes.NewReader(body), pass); !errors.Is(err, ErrInvalidArchive) {
			t.Fatalf("accepted damaged archive: %v", err)
		}
	}
}
