package adminauth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

const (
	TOTPStep      = 30 * time.Second
	RecoveryCount = 8
)

var base32Secret = base32.StdEncoding.WithPadding(base32.NoPadding)

func NewSecret() ([]byte, error) {
	secret := make([]byte, 20)
	_, err := rand.Read(secret)
	return secret, err
}

func SecretText(secret []byte) string { return base32Secret.EncodeToString(secret) }

func TOTPURI(username, secret string) string {
	query := url.Values{"secret": {secret}, "issuer": {"ShipHub"}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/ShipHub:" + url.PathEscape(username) + "?" + query.Encode()
}

func IsTOTP(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, digit := range code {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func totp(secret []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0xf
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1000000)
}

// MatchTOTP evaluates every permitted window. The caller persists the matched
// counter with a conditional update to reject previously accepted time steps.
func MatchTOTP(secret []byte, code string, now time.Time) (int64, bool) {
	if !IsTOTP(code) {
		return -1, false
	}
	current := now.Unix() / int64(TOTPStep/time.Second)
	matched := int64(-1)
	for step := max(0, current-1); step <= current+1; step++ {
		if subtle.ConstantTimeCompare([]byte(totp(secret, step)), []byte(code)) == 1 {
			matched = step
		}
	}
	return matched, matched >= 0
}

func totpCipher(hmacSecret []byte) (cipher.AEAD, error) {
	if len(hmacSecret) < 32 {
		return nil, errors.New("a persistent SHIPHUB_HMAC_SECRET is required for TOTP")
	}
	var key [32]byte
	reader := hkdf.New(sha256.New, hmacSecret, nil, []byte("shiphub/admin/totp-secret/v1"))
	if _, err := io.ReadFull(reader, key[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func userAAD(id int64) []byte {
	return binary.BigEndian.AppendUint64([]byte("shiphub/admin/totp/v1\x00"), uint64(id))
}

func EncryptSecret(hmacSecret []byte, id int64, secret []byte) ([]byte, error) {
	aead, err := totpCipher(hmacSecret)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, secret, userAAD(id)), nil
}

func DecryptSecret(hmacSecret []byte, id int64, encrypted []byte) ([]byte, error) {
	aead, err := totpCipher(hmacSecret)
	if err != nil {
		return nil, err
	}
	nonceSize := aead.NonceSize()
	if len(encrypted) < nonceSize+aead.Overhead() {
		return nil, errors.New("invalid encrypted TOTP secret")
	}
	return aead.Open(nil, encrypted[:nonceSize], encrypted[nonceSize:], userAAD(id))
}

func recoveryDigest(code string) [sha256.Size]byte {
	normalized := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	return sha256.Sum256([]byte("shiphub/admin/recovery-code/v1\x00" + normalized))
}

func NewRecoveryCodes() (codes []string, hashes string, err error) {
	digests := make([]string, 0, RecoveryCount)
	seen := make(map[string]bool)
	for len(codes) < RecoveryCount {
		var raw [10]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, "", err
		}
		text := base32Secret.EncodeToString(raw[:])
		if seen[text] {
			continue
		}
		seen[text] = true
		codes = append(codes, text[:4]+"-"+text[4:8]+"-"+text[8:12]+"-"+text[12:])
		digest := recoveryDigest(text)
		digests = append(digests, hex.EncodeToString(digest[:]))
	}
	encoded, err := json.Marshal(digests)
	return codes, string(encoded), err
}

func RemoveRecoveryCode(hashes, code string) (next string, matched bool, err error) {
	var digests []string
	if err := json.Unmarshal([]byte(hashes), &digests); err != nil {
		return "", false, err
	}
	digest := recoveryDigest(code)
	match := -1
	for index, stored := range digests {
		decoded, err := hex.DecodeString(stored)
		if err != nil {
			return "", false, err
		}
		if subtle.ConstantTimeCompare(digest[:], decoded) == 1 {
			match = index
		}
	}
	if match < 0 {
		return "", false, nil
	}
	remaining, err := json.Marshal(append(digests[:match], digests[match+1:]...))
	return string(remaining), true, err
}
