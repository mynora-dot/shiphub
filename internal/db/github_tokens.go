package db

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

type GitHubTokenRecord struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	OwnerHint string    `json:"owner_hint"`
	TokenHint string    `json:"token_hint"`
	TokenEnc  []byte    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func MaskGitHubToken(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) <= 8 {
		return "••••"
	}
	prefix := s[:4]
	if strings.HasPrefix(s, "github_pat_") && len(s) > 16 {
		prefix = "github_pat_"
	}
	return prefix + "••••" + s[len(s)-4:]
}

func tokenCipher(hmacSecret []byte) (cipher.AEAD, error) {
	if len(hmacSecret) < 32 {
		return nil, errors.New("a persistent SHIPHUB_HMAC_SECRET (>=32 bytes) is required to encrypt GitHub tokens")
	}
	var key [32]byte
	reader := hkdf.New(sha256.New, hmacSecret, nil, []byte("shiphub/github/token/v1"))
	if _, err := io.ReadFull(reader, key[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func tokenAAD(id string) []byte {
	return []byte("shiphub/github/token/v1\x00" + id)
}

func EncryptGitHubToken(hmacSecret []byte, id, plaintext string) ([]byte, error) {
	aead, err := tokenCipher(hmacSecret)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, []byte(plaintext), tokenAAD(id)), nil
}

func DecryptGitHubToken(hmacSecret []byte, id string, encrypted []byte) (string, error) {
	aead, err := tokenCipher(hmacSecret)
	if err != nil {
		return "", err
	}
	nonceSize := aead.NonceSize()
	if len(encrypted) < nonceSize+aead.Overhead() {
		return "", errors.New("invalid encrypted GitHub token")
	}
	plain, err := aead.Open(nil, encrypted[:nonceSize], encrypted[nonceSize:], tokenAAD(id))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (d *DB) ListGitHubTokens(ctx context.Context) ([]GitHubTokenRecord, error) {
	rows, err := d.Read.QueryContext(ctx,
		`SELECT id, name, owner_hint, token_hint, created_at, updated_at FROM github_tokens ORDER BY created_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitHubTokenRecord{}
	for rows.Next() {
		var r GitHubTokenRecord
		if err := rows.Scan(&r.ID, &r.Name, &r.OwnerHint, &r.TokenHint, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) GetGitHubToken(ctx context.Context, id string) (GitHubTokenRecord, error) {
	var r GitHubTokenRecord
	err := d.Read.QueryRowContext(ctx,
		`SELECT id, name, owner_hint, token_enc, token_hint, created_at, updated_at FROM github_tokens WHERE id = ?`, id).
		Scan(&r.ID, &r.Name, &r.OwnerHint, &r.TokenEnc, &r.TokenHint, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (d *DB) CreateGitHubToken(ctx context.Context, r GitHubTokenRecord) error {
	_, err := d.Write.ExecContext(ctx,
		`INSERT INTO github_tokens (id, name, owner_hint, token_enc, token_hint, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		r.ID, r.Name, r.OwnerHint, r.TokenEnc, r.TokenHint)
	return err
}

func (d *DB) UpdateGitHubToken(ctx context.Context, id, name, ownerHint string, tokenEnc []byte, tokenHint string) error {
	var res sql.Result
	var err error
	if len(tokenEnc) > 0 {
		res, err = d.Write.ExecContext(ctx,
			`UPDATE github_tokens SET name = ?, owner_hint = ?, token_enc = ?, token_hint = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			name, ownerHint, tokenEnc, tokenHint, id)
	} else {
		res, err = d.Write.ExecContext(ctx,
			`UPDATE github_tokens SET name = ?, owner_hint = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			name, ownerHint, id)
	}
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (d *DB) DeleteGitHubToken(ctx context.Context, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM github_tokens WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}
