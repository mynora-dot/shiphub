package token

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const TTL = 30 * time.Minute

var (
	ErrInvalid = errors.New("invalid download token")
	ErrExpired = errors.New("download token expired")
)

type Claims struct {
	Kind     string `json:"k"`
	ID       int64  `json:"id"`
	Revision string `json:"rev,omitempty"`
	Expires  int64  `json:"exp"`
}

type Signer struct {
	key []byte
	now func() time.Time
}

func New(key []byte, clock func() time.Time) *Signer {
	if clock == nil {
		clock = time.Now
	}
	return &Signer{key: append([]byte(nil), key...), now: clock}
}

func (s *Signer) Issue(kind string, id int64, revision string) (string, time.Time) {
	expires := s.now().Add(TTL).UTC().Truncate(time.Second)
	body, _ := json.Marshal(Claims{Kind: kind, ID: id, Revision: revision, Expires: expires.Unix()})
	encoded := base64.RawURLEncoding.EncodeToString(body)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(s.mac(encoded)), expires
}

func (s *Signer) Verify(value string) (Claims, error) {
	var out Claims
	if len(value) > 1024 {
		return out, ErrInvalid
	}
	body, sig, ok := strings.Cut(value, ".")
	if !ok {
		return out, ErrInvalid
	}
	decodedSignature, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	if err != nil || !hmac.Equal(decodedSignature, s.mac(body)) {
		return out, ErrInvalid
	}
	bytes, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil || json.Unmarshal(bytes, &out) != nil || out.ID <= 0 || (out.Kind != "release" && out.Kind != "store") {
		return Claims{}, ErrInvalid
	}
	if s.now().Unix() >= out.Expires {
		return Claims{}, ErrExpired
	}
	return out, nil
}

func (s *Signer) mac(value string) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(value))
	return mac.Sum(nil)
}
