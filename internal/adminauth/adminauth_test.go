package adminauth

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestPasswordsAreSaltedAndChecked(t *testing.T) {
	password := "密码Pass123"
	one, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	two, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if one == two || strings.Contains(one, password) || !CheckPassword(one, password) ||
		CheckPassword(one, password+"!") || CheckPassword("", password) {
		t.Fatal("password hashing or verification failed")
	}
	for _, bad := range []string{"太短了", strings.Repeat("A", 73)} {
		if _, err := HashPassword(bad); err != ErrPasswordLength {
			t.Fatalf("invalid password was not rejected: %v", err)
		}
	}
}

func TestTOTPWindows(t *testing.T) {
	// Six-digit outputs using the SHA-1 secret and timestamps from RFC 6238, Appendix B.
	secret := []byte("12345678901234567890")
	for _, v := range []struct {
		unix int64
		code string
	}{
		{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"},
		{1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"},
	} {
		at := time.Unix(v.unix, 0)
		for _, shift := range []time.Duration{-TOTPStep, 0, TOTPStep} {
			if step, ok := MatchTOTP(secret, v.code, at.Add(shift)); !ok || step != v.unix/30 {
				t.Errorf("time %d, shift %v: received step %d, valid=%t", v.unix, shift, step, ok)
			}
		}
		if _, ok := MatchTOTP(secret, v.code, at.Add(2*TOTPStep)); ok {
			t.Errorf("time %d: accepted a two-window-old code", v.unix)
		}
	}
	for _, invalid := range []string{"abc123", "00000", "１２３４５６"} {
		if _, ok := MatchTOTP(secret, invalid, time.Unix(59, 0)); ok {
			t.Errorf("accepted invalid code %q", invalid)
		}
	}
}

func TestSecretEncryptionBindsAccount(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	master := bytes.Repeat([]byte{1}, 32)
	ciphertext, err := EncryptSecret(master, 4, secret)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncryptSecret(master, 4, secret)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, secret) || bytes.Equal(ciphertext, again) {
		t.Fatal("expected encrypted secret with fresh nonce")
	}
	opened, err := DecryptSecret(master, 4, ciphertext)
	if err != nil || !bytes.Equal(opened, secret) {
		t.Fatalf("cannot decrypt the enrolled secret: %v", err)
	}
	if _, err := DecryptSecret(master, 5, ciphertext); err == nil {
		t.Fatal("secret could be moved to another account")
	}
	if _, err := DecryptSecret(bytes.Repeat([]byte{2}, 32), 4, ciphertext); err == nil {
		t.Fatal("decryption worked with another master key")
	}
	ciphertext[len(ciphertext)-1] ^= 1
	if _, err := DecryptSecret(master, 4, ciphertext); err == nil {
		t.Fatal("modified ciphertext was accepted")
	}
}

func TestRecoveryCodesAreHashedAndIndividuallyRemoved(t *testing.T) {
	codes, hashes, err := NewRecoveryCodes()
	if err != nil || len(codes) != 8 {
		t.Fatalf("generate 8 recovery codes: %v", err)
	}
	for _, code := range codes {
		if strings.Contains(hashes, code) || strings.Contains(hashes, strings.ReplaceAll(code, "-", "")) {
			t.Fatal("plaintext code appeared in recovery hashes")
		}
	}
	for _, code := range codes {
		next, ok, err := RemoveRecoveryCode(hashes, strings.ToLower(code))
		if err != nil || !ok {
			t.Fatalf("recovery code missing: %v", err)
		}
		if _, ok, err := RemoveRecoveryCode(next, code); err != nil || ok {
			t.Fatalf("consumed recovery code still accepted: %v", err)
		}
		hashes = next
	}
	if hashes != "[]" {
		t.Fatal("unexpected recovery hashes remaining")
	}
}
