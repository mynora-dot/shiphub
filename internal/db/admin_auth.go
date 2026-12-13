package db

import (
	"context"
	"database/sql"
)

type AdminUser struct {
	ID, AuthVersion, LastTOTPStep int64
	Username, PasswordHash        string
	TOTPSecret                    []byte
	TOTPEnabled                   bool
	RecoveryHashes                string
}

const adminUserSelect = `SELECT id, username, password_hash, totp_secret_enc, totp_enabled,
	recovery_codes_json, totp_last_step, auth_version FROM admin_users`

func scanAdmin(row *sql.Row) (AdminUser, error) {
	var user AdminUser
	err := row.Scan(&user.ID, &user.Username, &user.PasswordHash, &user.TOTPSecret, &user.TOTPEnabled,
		&user.RecoveryHashes, &user.LastTOTPStep, &user.AuthVersion)
	return user, err
}

func (d *DB) HasAdminUsers(ctx context.Context) (bool, error) {
	var present bool
	err := d.Read.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM admin_users)`).Scan(&present)
	return present, err
}

func (d *DB) InitializeAdmin(ctx context.Context, username, passwordHash string) error {
	_, err := d.Write.ExecContext(ctx, `INSERT INTO admin_users(username, password_hash)
		SELECT ?, ? WHERE NOT EXISTS (SELECT 1 FROM admin_users)`, username, passwordHash)
	return err
}

func (d *DB) AdminByUsername(ctx context.Context, username string) (AdminUser, error) {
	return scanAdmin(d.Read.QueryRowContext(ctx, adminUserSelect+` WHERE username=?`, username))
}

func (d *DB) AdminByID(ctx context.Context, id int64) (AdminUser, error) {
	return scanAdmin(d.Read.QueryRowContext(ctx, adminUserSelect+` WHERE id=?`, id))
}

func (d *DB) AdminSession(ctx context.Context, id, version int64) (username string, totpEnabled bool, err error) {
	err = d.Read.QueryRowContext(ctx, `SELECT username, totp_enabled FROM admin_users WHERE id=? AND auth_version=?`,
		id, version).Scan(&username, &totpEnabled)
	return
}

func (d *DB) ChangeAdminPassword(ctx context.Context, user AdminUser, hash string) (bool, error) {
	return changed(d.Write.ExecContext(ctx, `UPDATE admin_users SET password_hash=?, auth_version=auth_version+1,
		updated_at=CURRENT_TIMESTAMP WHERE id=? AND auth_version=?`, hash, user.ID, user.AuthVersion))
}

func (d *DB) EnableAdminTOTP(ctx context.Context, user AdminUser, secret []byte, hashes string, step int64) (bool, error) {
	return changed(d.Write.ExecContext(ctx, `UPDATE admin_users SET totp_secret_enc=?, totp_enabled=1, recovery_codes_json=?,
		totp_last_step=?, auth_version=auth_version+1, updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND auth_version=? AND totp_enabled=0`, secret, hashes, step, user.ID, user.AuthVersion))
}

func (d *DB) DisableAdminTOTP(ctx context.Context, user AdminUser, step *int64) (bool, error) {
	return changed(d.Write.ExecContext(ctx, `UPDATE admin_users SET totp_secret_enc=NULL, totp_enabled=0, recovery_codes_json='[]',
		totp_last_step=-1, auth_version=auth_version+1, updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND auth_version=? AND totp_enabled=1 AND (? IS NULL OR totp_last_step < ?)`,
		user.ID, user.AuthVersion, step, step))
}

func (d *DB) ConsumeAdminTOTPStep(ctx context.Context, user AdminUser, step int64) (bool, error) {
	return changed(d.Write.ExecContext(ctx, `UPDATE admin_users SET totp_last_step=?, updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND auth_version=? AND totp_enabled=1 AND totp_last_step < ?`,
		step, user.ID, user.AuthVersion, step))
}

func (d *DB) ConsumeAdminRecoveryCode(ctx context.Context, user AdminUser, hashes string) (bool, error) {
	return changed(d.Write.ExecContext(ctx, `UPDATE admin_users SET recovery_codes_json=?, updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND auth_version=? AND totp_enabled=1 AND recovery_codes_json=?`,
		hashes, user.ID, user.AuthVersion, user.RecoveryHashes))
}

func changed(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}
