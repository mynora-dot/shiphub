package db

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

type StorageCredentialRecord struct {
	ProviderID         string
	AccessKeyIDEnc     []byte
	AccessKeySecretEnc []byte
	SessionTokenEnc    []byte
	KeyIDHint          string
	UpdatedAt          time.Time
}

func MaskAccessKey(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) <= 8 {
		return "••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

func storageCredCipher(hmacSecret []byte) (cipher.AEAD, error) {
	if len(hmacSecret) < 32 {
		return nil, errShortHMACSecret
	}
	var key [32]byte
	reader := hkdf.New(sha256.New, hmacSecret, nil, []byte("shiphub/storage/credential/v1"))
	if _, err := io.ReadFull(reader, key[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

var errShortHMACSecret = errorString("a persistent SHIPHUB_HMAC_SECRET (>=32 bytes) is required to encrypt storage credentials")

type errorString string

func (e errorString) Error() string { return string(e) }

func storageCredAAD(providerID, field string) []byte {
	return []byte("shiphub/storage/credential/v1\x00" + providerID + "\x00" + field)
}

func encryptStorageField(hmacSecret []byte, providerID, field, plaintext string) ([]byte, error) {
	aead, err := storageCredCipher(hmacSecret)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, []byte(plaintext), storageCredAAD(providerID, field)), nil
}

func decryptStorageField(hmacSecret []byte, providerID, field string, encrypted []byte) (string, error) {
	if len(encrypted) == 0 {
		return "", nil
	}
	aead, err := storageCredCipher(hmacSecret)
	if err != nil {
		return "", err
	}
	nonceSize := aead.NonceSize()
	if len(encrypted) < nonceSize+aead.Overhead() {
		return "", errorString("invalid encrypted storage credential")
	}
	plain, err := aead.Open(nil, encrypted[:nonceSize], encrypted[nonceSize:], storageCredAAD(providerID, field))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (d *DB) UpsertStorageCredentials(ctx context.Context, hmacSecret []byte, providerID, keyID, keySecret, sessionToken string) (string, error) {
	idEnc, err := encryptStorageField(hmacSecret, providerID, "access_key_id", keyID)
	if err != nil {
		return "", err
	}
	secEnc, err := encryptStorageField(hmacSecret, providerID, "access_key_secret", keySecret)
	if err != nil {
		return "", err
	}
	var sessEnc []byte
	if sessionToken != "" {
		sessEnc, err = encryptStorageField(hmacSecret, providerID, "session_token", sessionToken)
		if err != nil {
			return "", err
		}
	}
	hint := MaskAccessKey(keyID)
	_, err = d.Write.ExecContext(ctx, `
		INSERT INTO storage_credentials (provider_id, access_key_id_enc, access_key_secret_enc, session_token_enc, key_id_hint, updated_at)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(provider_id) DO UPDATE SET
			access_key_id_enc = excluded.access_key_id_enc,
			access_key_secret_enc = excluded.access_key_secret_enc,
			session_token_enc = excluded.session_token_enc,
			key_id_hint = excluded.key_id_hint,
			updated_at = CURRENT_TIMESTAMP`,
		providerID, idEnc, secEnc, sessEnc, hint)
	return hint, err
}

func (d *DB) GetStorageCredentials(ctx context.Context, hmacSecret []byte, providerID string) (keyID, keySecret, sessionToken string, err error) {
	var idEnc, secEnc, sessEnc []byte
	err = d.Read.QueryRowContext(ctx,
		`SELECT access_key_id_enc, access_key_secret_enc, session_token_enc FROM storage_credentials WHERE provider_id = ?`,
		providerID).Scan(&idEnc, &secEnc, &sessEnc)
	if err != nil {
		return "", "", "", err
	}
	keyID, err = decryptStorageField(hmacSecret, providerID, "access_key_id", idEnc)
	if err != nil {
		return "", "", "", err
	}
	keySecret, err = decryptStorageField(hmacSecret, providerID, "access_key_secret", secEnc)
	if err != nil {
		return "", "", "", err
	}
	sessionToken, err = decryptStorageField(hmacSecret, providerID, "session_token", sessEnc)
	return keyID, keySecret, sessionToken, err
}

func (d *DB) ListStorageCredentialHints(ctx context.Context) (map[string]string, error) {
	rows, err := d.Read.QueryContext(ctx, `SELECT provider_id, key_id_hint FROM storage_credentials`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, hint string
		if err := rows.Scan(&id, &hint); err != nil {
			return nil, err
		}
		out[id] = hint
	}
	return out, rows.Err()
}

func (d *DB) DeleteStorageCredentials(ctx context.Context, providerID string) error {
	_, err := d.Write.ExecContext(ctx, `DELETE FROM storage_credentials WHERE provider_id = ?`, providerID)
	return err
}
