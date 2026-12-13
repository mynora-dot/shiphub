package adminauth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"shiphub/internal/config"
	"shiphub/internal/db"
)

var ErrPasswordLength = errors.New("password must contain at least 8 characters and at most 72 bytes")

func HashPassword(password string) (string, error) {
	if len(password) > 72 || utf8.RuneCountInString(password) < 8 {
		return "", ErrPasswordLength
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

// An unknown username still incurs a bcrypt check at the same cost.
const dummyPasswordHash = "$2a$10$XajjQvNhvvRt5GSeFk1xFeyqRrsxkhBkUiQeg0dt.wU1qD4aFDcga"

func CheckPassword(hash, password string) bool {
	valid := hash != "" && len(password) <= 72
	if !valid {
		hash = dummyPasswordHash
		password = ""
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil && valid
}

func Bootstrap(ctx context.Context, database *db.DB, env config.Env) error {
	if env.AdminPassword == "" && (env.Dev || env.AdminKey != "") {
		return nil
	}
	hasAdmin, err := database.HasAdminUsers(ctx)
	if err != nil {
		return err
	}
	if hasAdmin {
		return nil
	}
	if env.AdminPassword == "" {
		return errors.New("production requires an admin account or SHIPHUB_ADMIN_KEY")
	}
	username := env.AdminUser
	if username == "" {
		username = "admin"
	}
	if len(username) > 128 || strings.TrimSpace(username) != username ||
		strings.ContainsRune(username, ':') || strings.IndexFunc(username, unicode.IsControl) >= 0 {
		return errors.New("SHIPHUB_ADMIN_USER is not a valid username")
	}
	hash, err := HashPassword(env.AdminPassword)
	if err != nil {
		return fmt.Errorf("SHIPHUB_ADMIN_PASSWORD: %w", err)
	}
	return database.InitializeAdmin(ctx, username, hash)
}
