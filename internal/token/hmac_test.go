package token

import (
	"errors"
	"testing"
	"time"
)

func TestTokenLifecycle(t *testing.T) {
	now := time.Unix(1700000000, 0)
	signer := New([]byte("long reliable test-only secret"), func() time.Time { return now })
	value, expires := signer.Issue("store", 7, "abc")
	claims, err := signer.Verify(value)
	if err != nil || claims.ID != 7 || claims.Kind != "store" || claims.Revision != "abc" || expires != now.Add(TTL).UTC() {
		t.Fatalf("unexpected claims: %+v %v", claims, err)
	}
	if _, err := signer.Verify("!" + value[1:]); !errors.Is(err, ErrInvalid) {
		t.Fatal("modified token was accepted")
	}
	now = now.Add(TTL)
	if _, err := signer.Verify(value); !errors.Is(err, ErrExpired) {
		t.Fatal("expired token was accepted")
	}
}
