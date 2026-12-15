package storage

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"shiphub/internal/config"
)

type cdnSigner struct {
	base  *url.URL
	mode  string
	param string
	key   string
}

func newCDNSigner(name string, cfg config.Provider, resolve CDNKeyResolver) (*cdnSigner, error) {
	if cfg.CDNAuthMode == "" {
		return nil, nil
	}
	base, err := url.Parse(cfg.Domain)
	if err != nil || base.Scheme == "" || base.Host == "" || (base.Path != "" && base.Path != "/") {
		return nil, fmt.Errorf("storage_providers.%s.domain: expected an origin URL with no path", name)
	}
	key, err := cdnAuthKeyFor(name, cfg, resolve)
	if err != nil {
		return nil, err
	}
	param := cfg.CDNAuthParam
	if param == "" {
		switch cfg.CDNAuthMode {
		case "aliyun-type-a":
			param = "auth_key"
		case "tencent-type-a":
			param = "sign"
		}
	}
	return &cdnSigner{
		base:  base,
		mode:  cfg.CDNAuthMode,
		param: param,
		key:   key,
	}, nil
}

func (c *cdnSigner) enabled() bool {
	return c != nil && c.mode != ""
}

func (c *cdnSigner) requiresAuth() bool {
	return c != nil && c.mode != "" && c.mode != "none"
}

func encodeObjectURI(objectKey string) string {
	trimmed := strings.TrimPrefix(objectKey, "/")
	if trimmed == "" {
		return "/"
	}
	parts := strings.Split(trimmed, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/" + strings.Join(parts, "/")
}

func (c *cdnSigner) unsignedURL(objectKey string) string {
	uri := encodeObjectURI(objectKey)
	return fmt.Sprintf("%s://%s%s", c.base.Scheme, c.base.Host, uri)
}

func (c *cdnSigner) sign(objectKey string, ttl time.Duration, now time.Time) (string, error) {
	if !c.enabled() {
		return "", errors.New("cdn signer is not enabled")
	}
	uri := encodeObjectURI(objectKey)
	if c.mode == "none" {
		return fmt.Sprintf("%s://%s%s", c.base.Scheme, c.base.Host, uri), nil
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	randHex := hex.EncodeToString(nonce[:])
	return c.signWith(uri, now.Add(ttl).Unix(), randHex, "0")
}

func (c *cdnSigner) signWith(uri string, timestamp int64, randStr, uid string) (string, error) {
	switch c.mode {
	case "aliyun-type-a", "tencent-type-a":
		raw := fmt.Sprintf("%s-%d-%s-%s-%s", uri, timestamp, randStr, uid, c.key)
		sum := md5.Sum([]byte(raw))
		token := fmt.Sprintf("%d-%s-%s-%s", timestamp, randStr, uid, hex.EncodeToString(sum[:]))
		return fmt.Sprintf("%s://%s%s?%s=%s", c.base.Scheme, c.base.Host, uri, url.QueryEscape(c.param), token), nil
	default:
		return "", fmt.Errorf("unsupported cdn_auth_mode: %s", c.mode)
	}
}
