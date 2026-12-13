package api

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/skip2/go-qrcode"
	"shiphub/internal/adminauth"
	"shiphub/internal/db"
)

func (s *sessions) startChallenge(c *gin.Context, user db.AdminUser) {
	value, hash, err := randomToken()
	if err != nil {
		fail(c, err)
		return
	}
	now := s.now()
	s.mu.Lock()
	for key, item := range s.challenges {
		if !now.Before(item.expires) {
			delete(s.challenges, key)
		}
	}
	if len(s.challenges) >= maxAuthEntries {
		s.mu.Unlock()
		Failure(c, http.StatusTooManyRequests, Limited, "too many pending login challenges")
		return
	}
	s.challenges[hash] = authChallenge{authSession: authSession{
		userID: user.ID, version: user.AuthVersion, expires: now.Add(challengeLifetime),
	}}
	s.mu.Unlock()
	Success(c, http.StatusOK, gin.H{"authenticated": false, "requires_2fa": true, "challenge_token": value})
}

func (s *sessions) challengeAttempt(hash [sha256.Size]byte) (authChallenge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	challenge, ok := s.challenges[hash]
	if !ok || !s.now().Before(challenge.expires) {
		delete(s.challenges, hash)
		return authChallenge{}, false
	}
	challenge.attempts++
	if challenge.attempts >= challengeAttempts {
		delete(s.challenges, hash)
	} else {
		s.challenges[hash] = challenge
	}
	return challenge, true
}

func rejectChallenge(c *gin.Context) {
	Failure(c, http.StatusUnauthorized, Unauthorized, "invalid verification code or expired challenge")
}

func (s *sessions) verifyChallenge(c *gin.Context) {
	if !s.credentialsOrigin(c) {
		return
	}
	var in struct {
		Token string `json:"challenge_token"`
		Code  string `json:"code"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	in.Code = strings.TrimSpace(in.Code)
	if in.Token == "" || in.Code == "" {
		invalid(c, "challenge_token and code are required")
		return
	}

	s.accountChange.Lock()
	defer s.accountChange.Unlock()
	hash := sha256.Sum256([]byte(in.Token))
	challenge, valid := s.challengeAttempt(hash)
	if !valid {
		rejectChallenge(c)
		return
	}
	user, err := s.database.AdminByID(c.Request.Context(), challenge.userID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!user.TOTPEnabled || user.AuthVersion != challenge.version) {
		rejectChallenge(c)
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	value, sessionHash, err := randomToken()
	if err != nil {
		fail(c, err)
		return
	}
	accepted, err := s.consumeSecondFactor(c, user, in.Code)
	if err != nil {
		fail(c, err)
		return
	}
	if !accepted {
		rejectChallenge(c)
		return
	}

	s.mu.Lock()
	delete(s.challenges, hash)
	s.mu.Unlock()
	s.installSession(c, user, value, sessionHash)
}

func (s *sessions) consumeSecondFactor(c *gin.Context, user db.AdminUser, code string) (bool, error) {
	ctx := c.Request.Context()
	if adminauth.IsTOTP(code) {
		step, matched, err := s.matchUserTOTP(user, code)
		if err != nil || !matched {
			return false, err
		}
		return s.database.ConsumeAdminTOTPStep(ctx, user, step)
	}
	remaining, matched, err := adminauth.RemoveRecoveryCode(user.RecoveryHashes, code)
	if err != nil || !matched {
		return false, err
	}
	return s.database.ConsumeAdminRecoveryCode(ctx, user, remaining)
}

func (s *sessions) matchUserTOTP(user db.AdminUser, code string) (int64, bool, error) {
	secret, err := adminauth.DecryptSecret(s.hmacSecret, user.ID, user.TOTPSecret)
	if err != nil {
		return -1, false, err
	}
	step, matched := adminauth.MatchTOTP(secret, code, s.now())
	return step, matched && step > user.LastTOTPStep, nil
}

func (s *sessions) setupTOTP(c *gin.Context) {
	identity, user, ok := s.account(c)
	if !ok {
		return
	}
	if user.TOTPEnabled {
		invalid(c, "two-step verification is already enabled")
		return
	}
	if s.ephemeral || len(s.hmacSecret) < 32 {
		invalid(c, "set a persistent SHIPHUB_HMAC_SECRET before enabling two-step verification")
		return
	}
	secret, err := adminauth.NewSecret()
	if err != nil {
		fail(c, err)
		return
	}
	text := adminauth.SecretText(secret)
	uri := adminauth.TOTPURI(user.Username, text)
	png, err := qrcode.Encode(uri, qrcode.Medium, 256)
	if err != nil {
		fail(c, err)
		return
	}
	s.accountChange.Lock()
	defer s.accountChange.Unlock()
	if !s.sessionCurrent(c, identity) {
		return
	}
	s.mu.Lock()
	s.enrollments[identity.hash] = totpEnrollment{secret: secret, expires: s.now().Add(enrollmentLifetime)}
	s.mu.Unlock()
	Success(c, http.StatusOK, gin.H{"secret": text, "otpauth_uri": uri, "qr_png_base64": png})
}

func (s *sessions) enableTOTP(c *gin.Context) {
	identity, user, ok := s.account(c)
	if !ok {
		return
	}
	if user.TOTPEnabled {
		invalid(c, "two-step verification is already enabled")
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	s.accountChange.Lock()
	defer s.accountChange.Unlock()
	if !s.sessionCurrent(c, identity) {
		return
	}
	now := s.now()
	s.mu.Lock()
	pending, found := s.enrollments[identity.hash]
	if found && !now.Before(pending.expires) {
		delete(s.enrollments, identity.hash)
		found = false
	}
	s.mu.Unlock()
	if !found {
		invalid(c, "start two-step verification setup before confirming the code")
		return
	}
	step, matched := adminauth.MatchTOTP(pending.secret, strings.TrimSpace(in.Code), now)
	if !matched {
		Failure(c, http.StatusForbidden, Forbidden, "invalid verification code")
		return
	}
	encrypted, err := adminauth.EncryptSecret(s.hmacSecret, user.ID, pending.secret)
	if err != nil {
		fail(c, err)
		return
	}
	codes, hashes, err := adminauth.NewRecoveryCodes()
	if err != nil {
		fail(c, err)
		return
	}
	changed, err := s.database.EnableAdminTOTP(c.Request.Context(), user, encrypted, hashes, step)
	if s.accountChanged(c, identity, changed, err) {
		Success(c, http.StatusOK, gin.H{"totp_enabled": true, "recovery_codes": codes})
	}
}

func (s *sessions) disableTOTP(c *gin.Context) {
	identity, user, ok := s.account(c)
	if !ok {
		return
	}
	if !user.TOTPEnabled {
		invalid(c, "two-step verification is already disabled")
		return
	}
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	in.Code = strings.TrimSpace(in.Code)
	if (in.Password == "") == (in.Code == "") {
		invalid(c, "provide your password or a verification code")
		return
	}
	if in.Password != "" && !adminauth.CheckPassword(user.PasswordHash, in.Password) {
		Failure(c, http.StatusForbidden, Forbidden, "incorrect current password")
		return
	}
	s.accountChange.Lock()
	defer s.accountChange.Unlock()
	if !s.sessionCurrent(c, identity) {
		return
	}
	var usedStep *int64
	if in.Code != "" {
		// Load the current counter after acquiring the lock so a code just used
		// to log in cannot also authorize disabling the second factor.
		var err error
		user, err = s.database.AdminByID(c.Request.Context(), user.ID)
		if err != nil {
			authAccountError(c, err)
			return
		}
		step, matched, err := s.matchUserTOTP(user, in.Code)
		if err != nil {
			fail(c, err)
			return
		}
		if !matched {
			Failure(c, http.StatusForbidden, Forbidden, "invalid or previously used verification code")
			return
		}
		usedStep = &step
	}
	changed, err := s.database.DisableAdminTOTP(c.Request.Context(), user, usedStep)
	if s.accountChanged(c, identity, changed, err) {
		user.TOTPEnabled = false
		Success(c, http.StatusOK, profileFor(user))
	}
}
