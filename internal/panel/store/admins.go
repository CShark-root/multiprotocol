package store

import (
	"context"
	"database/sql"
	"time"
)

type Admin struct {
	AuthVersion  int64 `json:"-"`
	ID           int64
	Username     string
	PasswordHash string `json:"-"`
	TOTPSecret   string `json:"-"` // "" = two-factor authentication off
	CreatedAt    time.Time
}

func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM admins`).Scan(&n)
	return n, err
}

// CreateFirstAdmin inserts the admin only while the table is empty, so two
// concurrent setup requests cannot both succeed. It returns ErrConflict once
// an admin exists.
func (s *Store) CreateFirstAdmin(ctx context.Context, username, passwordHash string, now time.Time) (Admin, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO admins (username, password_hash, created_at)
		SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM admins)`,
		username, passwordHash, now.Unix())
	if err != nil {
		return Admin{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Admin{}, err
	}
	if n == 0 {
		return Admin{}, ErrConflict
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Admin{}, err
	}
	return Admin{ID: id, Username: username, PasswordHash: passwordHash, CreatedAt: fromUnix(now.Unix())}, nil
}

const adminColumns = `id, username, password_hash, COALESCE(totp_secret, ''), created_at, auth_version`

func (s *Store) AdminByUsername(ctx context.Context, username string) (Admin, error) {
	return scanAdmin(s, s.db.QueryRowContext(ctx, `SELECT `+adminColumns+` FROM admins WHERE username = ?`, username))
}

func (s *Store) AdminByID(ctx context.Context, id int64) (Admin, error) {
	return scanAdmin(s, s.db.QueryRowContext(ctx, `SELECT `+adminColumns+` FROM admins WHERE id = ?`, id))
}

// AdminBySession reads the session and credentials from one database snapshot.
func (s *Store) AdminBySession(ctx context.Context, tokenHash string, now time.Time) (Admin, error) {
	return scanAdmin(s, s.db.QueryRowContext(ctx, `SELECT `+adminColumns+` FROM admins
		WHERE id = (SELECT admin_id FROM sessions WHERE token_hash=? AND expires_at>?)`, tokenHash, now.Unix()))
}

// Credential changes invalidate concurrent logins and revoke old sessions in
// the same transaction. An empty keepHash signs out every session.
func (s *Store) changeCredentials(ctx context.Context, admin Admin, keepHash, query string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	args = append(args, admin.ID, admin.AuthVersion)
	query += " WHERE id=? AND auth_version=?"
	if keepHash != "" {
		query += " AND EXISTS (SELECT 1 FROM sessions WHERE admin_id=admins.id AND token_hash=?)"
		args = append(args, keepHash)
	}
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE admin_id=? AND token_hash<>?`, admin.ID, keepHash); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ChangeAdminPassword(ctx context.Context, admin Admin, hash, keepHash string, disableTOTP bool) error {
	query := `UPDATE admins SET password_hash=?, auth_version=auth_version+1`
	if disableTOTP {
		query += ", totp_secret=NULL, totp_step=-1"
	}
	return s.changeCredentials(ctx, admin, keepHash, query, hash)
}

func (s *Store) SetAdminTOTP(ctx context.Context, admin Admin, secret string, step int64, keepHash string) error {
	encrypted, err := s.cipher.encrypt("admin TOTP secret", secret)
	if err != nil {
		return err
	}
	return s.changeCredentials(ctx, admin, keepHash, `UPDATE admins SET totp_secret=?, totp_step=?, auth_version=auth_version+1`, sql.NullString{String: encrypted, Valid: encrypted != ""}, step)
}

func (s *Store) ConsumeTOTP(ctx context.Context, admin Admin, step int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE admins SET totp_step=? WHERE id=? AND auth_version=? AND totp_step<?`, step, admin.ID, admin.AuthVersion, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func scanAdmin(s *Store, row *sql.Row) (Admin, error) {
	var a Admin
	var created int64
	if err := row.Scan(&a.ID, &a.Username, &a.PasswordHash, &a.TOTPSecret, &created, &a.AuthVersion); err != nil {
		return Admin{}, notFound(err)
	}
	var err error
	if a.TOTPSecret, err = s.cipher.decrypt("admin TOTP secret", a.TOTPSecret); err != nil {
		return Admin{}, err
	}
	a.CreatedAt = fromUnix(created)
	return a, nil
}

func (s *Store) AdminUsernames(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT username FROM admins ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
