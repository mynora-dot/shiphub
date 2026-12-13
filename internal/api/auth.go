package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/adminauth"
	"shiphub/internal/config"
	"shiphub/internal/db"
)

const (
	sessionCookie      = "shiphub_session"
	sessionLifetime    = 12 * time.Hour
	challengeLifetime  = 5 * time.Minute
	enrollmentLifetime = 10 * time.Minute
	challengeAttempts  = 5
	maxAuthEntries     = 128
	identityKey        = "admin_identity"
	modePassword       = "password"
	modeAdminKey       = "admin_key"
)

type authSession struct {
	userID, version int64
	expires         time.Time
}

type authChallenge struct {
	authSession
	attempts int
}

type totpEnrollment struct {
	secret  []byte
	expires time.Time
}

type adminProfile struct {
	Authenticated bool   `json:"authenticated"`
	Username      string `json:"username"`
	TOTPEnabled   bool   `json:"totp_enabled"`
	Mode          string `json:"auth_mode"`
}

type loginResult struct {
	adminProfile
	Requires2FA bool `json:"requires_2fa"`
}

type adminIdentity struct {
	adminProfile
	authSession
	hash [sha256.Size]byte
}

type sessions struct {
	key, origin string
	dev, secure bool
	hmacSecret  []byte
	ephemeral   bool
	database    *db.DB
	now         func() time.Time

	// Readers see the old or new account version together with its session state.
	accountChange sync.RWMutex
	mu            sync.Mutex
	active        map[[sha256.Size]byte]authSession
	challenges    map[[sha256.Size]byte]authChallenge
	enrollments   map[[sha256.Size]byte]totpEnrollment
}

func newSessions(e config.Env, database *db.DB) *sessions {
	u, _ := url.Parse(e.PublicURL)
	origin := ""
	if u != nil && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}
	return &sessions{
		key: e.AdminKey, origin: origin, dev: e.Dev, secure: strings.HasPrefix(origin, "https://"),
		hmacSecret: e.HMACSecret, ephemeral: e.EphemeralHMAC, database: database, now: time.Now,
		active: make(map[[sha256.Size]byte]authSession), challenges: make(map[[sha256.Size]byte]authChallenge),
		enrollments: make(map[[sha256.Size]byte]totpEnrollment),
	}
}

func randomToken() (value string, hash [sha256.Size]byte, err error) {
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return "", hash, err
	}
	value = base64.RawURLEncoding.EncodeToString(secret[:])
	return value, sha256.Sum256([]byte(value)), nil
}

func (s *sessions) equal(value string) bool {
	a, b := sha256.Sum256([]byte(value)), sha256.Sum256([]byte(s.key))
	return s.key != "" && subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func (s *sessions) allowedOrigin(c *gin.Context) bool {
	origin := c.GetHeader("Origin")
	if origin == "" || origin == s.origin {
		return true
	}
	if s.dev {
		switch origin {
		case "http://localhost:5173", "http://127.0.0.1:5173", "http://localhost:8080", "http://127.0.0.1:8080":
			return true
		}
	}
	return false
}

func (s *sessions) credentialsOrigin(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	if !s.allowedOrigin(c) {
		Failure(c, http.StatusForbidden, Forbidden, "invalid origin")
		return false
	}
	return true
}

func (s *sessions) login(c *gin.Context) {
	if !s.credentialsOrigin(c) {
		return
	}
	var in struct {
		AdminKey string `json:"admin_key"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	if in.AdminKey != "" {
		if in.Username != "" || in.Password != "" {
			invalid(c, "provide one login method")
			return
		}
		if !s.equal(in.AdminKey) {
			Failure(c, http.StatusUnauthorized, Unauthorized, "invalid admin key")
			return
		}
		s.accountChange.RLock()
		defer s.accountChange.RUnlock()
		s.issue(c, db.AdminUser{})
		return
	}
	if in.Username == "" || in.Password == "" {
		invalid(c, "username and password are required")
		return
	}
	user, err := s.database.AdminByUsername(c.Request.Context(), in.Username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		fail(c, err)
		return
	}
	if !adminauth.CheckPassword(user.PasswordHash, in.Password) || user.ID == 0 {
		Failure(c, http.StatusUnauthorized, Unauthorized, "invalid username or password")
		return
	}
	// Password checks run outside the lock. Recheck the account version before
	// issuing anything in case the password or the second factor just changed.
	s.accountChange.RLock()
	defer s.accountChange.RUnlock()
	if _, _, err := s.database.AdminSession(c.Request.Context(), user.ID, user.AuthVersion); err != nil {
		authAccountError(c, err)
		return
	}
	if user.TOTPEnabled {
		s.startChallenge(c, user)
		return
	}
	s.issue(c, user)
}

func profileFor(user db.AdminUser) adminProfile {
	mode := modePassword
	if user.ID == 0 {
		mode = modeAdminKey
	}
	return adminProfile{Authenticated: true, Username: user.Username, TOTPEnabled: user.TOTPEnabled, Mode: mode}
}

func (s *sessions) issue(c *gin.Context, user db.AdminUser) {
	value, hash, err := randomToken()
	if err != nil {
		fail(c, err)
		return
	}
	s.installSession(c, user, value, hash)
}

func (s *sessions) installSession(c *gin.Context, user db.AdminUser, value string, hash [sha256.Size]byte) {
	now := s.now()
	s.mu.Lock()
	var oldest [sha256.Size]byte
	var oldestExpiry time.Time
	if previous, err := c.Cookie(sessionCookie); err == nil {
		key := sha256.Sum256([]byte(previous))
		delete(s.active, key)
		delete(s.enrollments, key)
	}
	for key, item := range s.active {
		if !now.Before(item.expires) {
			delete(s.active, key)
			delete(s.enrollments, key)
		} else if oldestExpiry.IsZero() || item.expires.Before(oldestExpiry) {
			oldest, oldestExpiry = key, item.expires
		}
	}
	if len(s.active) >= maxAuthEntries {
		delete(s.active, oldest)
		delete(s.enrollments, oldest)
	}
	s.active[hash] = authSession{userID: user.ID, version: user.AuthVersion, expires: now.Add(sessionLifetime)}
	s.mu.Unlock()
	s.cookie(c, value, int(sessionLifetime.Seconds()))
	Success(c, http.StatusOK, loginResult{adminProfile: profileFor(user)})
}

func (s *sessions) cookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: sessionCookie, Value: value, Path: "/admin/api",
		HttpOnly: true, Secure: s.secure || c.Request.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (s *sessions) require(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead && !s.allowedOrigin(c) {
		Failure(c, http.StatusForbidden, Forbidden, "invalid origin")
		c.Abort()
		return
	}
	if s.equal(c.GetHeader("X-Admin-Key")) || s.checkBearer(c.GetHeader("Authorization")) {
		c.Set(identityKey, adminIdentity{adminProfile: profileFor(db.AdminUser{})})
		c.Next()
		return
	}
	identity, err := s.identifyCookie(c)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Failure(c, http.StatusUnauthorized, Unauthorized, "admin authentication required")
		} else {
			fail(c, err)
		}
		c.Abort()
		return
	}
	c.Set(identityKey, identity)
	c.Next()
}

func (s *sessions) identifyCookie(c *gin.Context) (adminIdentity, error) {
	value, err := c.Cookie(sessionCookie)
	if err != nil {
		return adminIdentity{}, sql.ErrNoRows
	}
	hash := sha256.Sum256([]byte(value))
	s.accountChange.RLock()
	defer s.accountChange.RUnlock()
	s.mu.Lock()
	session := s.active[hash]
	s.mu.Unlock()
	if !s.now().Before(session.expires) {
		return adminIdentity{}, sql.ErrNoRows
	}
	profile := profileFor(db.AdminUser{})
	if session.userID != 0 {
		username, enabled, err := s.database.AdminSession(c.Request.Context(), session.userID, session.version)
		if err != nil {
			return adminIdentity{}, err
		}
		profile = adminProfile{Authenticated: true, Username: username, TOTPEnabled: enabled, Mode: modePassword}
	}
	return adminIdentity{adminProfile: profile, authSession: session, hash: hash}, nil
}

func (s *sessions) checkBearer(header string) bool {
	auth := strings.Fields(header)
	return len(auth) == 2 && strings.EqualFold(auth[0], "Bearer") && s.equal(auth[1])
}

func (s *sessions) logout(c *gin.Context) {
	if value, err := c.Cookie(sessionCookie); err == nil {
		hash := sha256.Sum256([]byte(value))
		s.accountChange.Lock()
		s.mu.Lock()
		delete(s.active, hash)
		delete(s.enrollments, hash)
		s.mu.Unlock()
		s.accountChange.Unlock()
	}
	s.cookie(c, "", -1)
	Success(c, http.StatusOK, gin.H{"authenticated": false})
}

func (s *sessions) me(c *gin.Context) {
	identity := c.MustGet(identityKey).(adminIdentity)
	Success(c, http.StatusOK, identity.adminProfile)
}

func authAccountError(c *gin.Context, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		Failure(c, http.StatusUnauthorized, Unauthorized, "admin authentication required")
		return
	}
	fail(c, err)
}

func (s *sessions) account(c *gin.Context) (adminIdentity, db.AdminUser, bool) {
	identity := c.MustGet(identityKey).(adminIdentity)
	if identity.userID == 0 {
		Failure(c, http.StatusForbidden, Forbidden, "username and password session required")
		return identity, db.AdminUser{}, false
	}
	user, err := s.database.AdminByID(c.Request.Context(), identity.userID)
	if err == nil && identity.version != user.AuthVersion {
		err = sql.ErrNoRows
	}
	if err != nil {
		authAccountError(c, err)
		return identity, db.AdminUser{}, false
	}
	return identity, user, true
}

// Call with accountChange held to serialize account changes with logout and login verification.
func (s *sessions) sessionCurrent(c *gin.Context, identity adminIdentity) bool {
	s.mu.Lock()
	active := s.active[identity.hash]
	s.mu.Unlock()
	if active.userID != identity.userID || active.version != identity.version || !s.now().Before(active.expires) {
		authAccountError(c, sql.ErrNoRows)
		return false
	}
	return true
}

// SQL changes the version first. Keep the current cookie and discard every
// other session and outstanding challenge for the account.
func (s *sessions) accountChanged(c *gin.Context, identity adminIdentity, changed bool, err error) bool {
	if err != nil {
		fail(c, err)
		return false
	}
	if !changed {
		authAccountError(c, sql.ErrNoRows)
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, session := range s.active {
		if session.userID != identity.userID {
			continue
		}
		delete(s.enrollments, hash)
		if hash == identity.hash {
			session.version++
			s.active[hash] = session
		} else {
			delete(s.active, hash)
		}
	}
	for hash, challenge := range s.challenges {
		if challenge.userID == identity.userID {
			delete(s.challenges, hash)
		}
	}
	return true
}

func (s *sessions) changePassword(c *gin.Context) {
	identity, user, ok := s.account(c)
	if !ok {
		return
	}
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	if !adminauth.CheckPassword(user.PasswordHash, in.Current) {
		Failure(c, http.StatusForbidden, Forbidden, "incorrect current password")
		return
	}
	hash, err := adminauth.HashPassword(in.New)
	if errors.Is(err, adminauth.ErrPasswordLength) {
		invalid(c, err.Error())
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	s.accountChange.Lock()
	defer s.accountChange.Unlock()
	if !s.sessionCurrent(c, identity) {
		return
	}
	changed, err := s.database.ChangeAdminPassword(c.Request.Context(), user, hash)
	if s.accountChanged(c, identity, changed, err) {
		Success(c, http.StatusOK, profileFor(user))
	}
}
