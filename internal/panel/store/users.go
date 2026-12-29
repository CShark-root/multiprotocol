package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"
)

type User struct {
	ID                         int64
	Name                       string
	Note                       string
	Enabled                    bool
	TrafficLimit               int64 // bytes, 0 = unlimited
	TrafficUsed                int64
	SpeedLimitMbps             int
	QuotaAction                string
	ThrottledSpeedMbps         int
	ResetPeriod                string
	ExpireAt                   *time.Time // nil = never
	SubToken                   string
	AllowedInboundIDs          []int64
	UUID                       string // VLESS credential
	LastResetAt                time.Time
	AmneziaKey                 string
	GroupIDs, DeniedInboundIDs []int64
	SubHidden                  []int64 // inbounds left out of the subscription
	CreatedAt                  time.Time
	UpdatedAt                  time.Time
}

// UserFields are the admin-editable columns.
type UserFields struct {
	KeepEnabled                bool `json:"-"` // preserve the current value on update
	Name                       string
	Note                       string
	Enabled                    bool
	TrafficLimit               int64
	SpeedLimitMbps             int
	QuotaAction                string
	ThrottledSpeedMbps         int
	ResetPeriod                string
	ExpireAt                   *time.Time
	AmneziaKey                 string `json:"-"` // never include credentials in audit diffs
	GroupIDs, DeniedInboundIDs []int64
	SubHidden                  []int64
}

const userColumns = `id, name, note, enabled, traffic_limit, traffic_used, speed_limit_mbps,
	quota_action, throttled_speed_mbps, reset_period, expire_at, sub_token, uuid, last_reset_at,
	created_at, updated_at, amnezia_key, sub_hidden`

func (u User) QuotaExceeded() bool {
	return u.TrafficLimit > 0 && u.TrafficUsed >= u.TrafficLimit
}

func (u User) EffectiveSpeedMbps() int {
	if u.QuotaExceeded() && u.QuotaAction == "throttle" {
		if u.SpeedLimitMbps > 0 {
			return min(u.SpeedLimitMbps, u.ThrottledSpeedMbps)
		}
		return u.ThrottledSpeedMbps
	}
	return u.SpeedLimitMbps
}

// idList stores a list of ids as JSON ("" when empty).
func idList(ids []int64) string {
	if len(ids) == 0 {
		return ""
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

// InSubscription reports whether an inbound belongs in the user's
// subscription. Hiding an allowed inbound still permits direct links.
func (u User) InSubscription(inboundID int64) bool {
	return u.CanAccess(inboundID) && !slices.Contains(u.SubHidden, inboundID)
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+accessColumns+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		u, err := scanWithAccess(s, rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Store) GetUser(ctx context.Context, id int64) (User, error) {
	u, err := scanWithAccess(s, s.db.QueryRowContext(ctx, `SELECT `+accessColumns+` FROM users WHERE id = ?`, id))
	return u, notFound(err)
}

func (s *Store) GetUserByName(ctx context.Context, name string) (User, error) {
	u, err := scanWithAccess(s, s.db.QueryRowContext(ctx, `SELECT `+accessColumns+` FROM users WHERE name = ?`, name))
	return u, notFound(err)
}

func (s *Store) GetUserBySubToken(ctx context.Context, token string) (User, error) {
	u, err := scanWithAccess(s, s.db.QueryRowContext(ctx, `SELECT `+accessColumns+` FROM users WHERE sub_token_hash = ?`, s.cipher.tokenHash(token)))
	return u, notFound(err)
}

type TrafficAmount struct {
	Up   int64
	Down int64
}

// AddTraffic adds bytes to each user's counter and to today's daily row
// (server local date) in one transaction.
func (s *Store) AddTraffic(ctx context.Context, byUser map[int64]int64, now time.Time) error {
	amounts := make(map[int64]TrafficAmount, len(byUser))
	for id, bytes := range byUser {
		amounts[id] = TrafficAmount{Down: bytes}
	}
	return s.AddTrafficSample(ctx, amounts, now, false)
}

// QuotaReached coalesces committed quota crossings for the configuration loop.
func (s *Store) QuotaReached() <-chan struct{} { return s.quotaReached }

type trafficTx struct {
	*sql.Tx
	crossed bool
}

func (s *Store) inTrafficTx(ctx context.Context, write func(*trafficTx) error) error {
	var batch trafficTx
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		batch.Tx = tx
		return write(&batch)
	})
	if err == nil && batch.crossed {
		select {
		case s.quotaReached <- struct{}{}:
		default:
		}
	}
	return err
}

// AddTrafficSample records total traffic and, when enabled, its minute bucket.
func (s *Store) AddTrafficSample(ctx context.Context, byUser map[int64]TrafficAmount, now time.Time, detailed bool) error {
	return s.inTrafficTx(ctx, func(tx *trafficTx) error {
		return addTrafficSample(ctx, tx, byUser, now, detailed)
	})
}

func addTrafficSample(ctx context.Context, tx *trafficTx, byUser map[int64]TrafficAmount, now time.Time, detailed bool) error {
	return recordTraffic(ctx, tx, byUser, now, detailed, false)
}

// Replayed samples still belong in history after a quota reset.
func recordTraffic(ctx context.Context, tx *trafficTx, byUser map[int64]TrafficAmount, now time.Time, detailed, replay bool) error {
	day := now.Local().Format(time.DateOnly)
	minute := now.Truncate(time.Minute).Unix()
	for id, amount := range byUser {
		bytes := amount.Up + amount.Down
		var used, limit, lastReset int64
		err := tx.QueryRowContext(ctx,
			`UPDATE users SET traffic_used = traffic_used + CASE WHEN ? AND last_reset_at > ? THEN 0 ELSE ? END,
updated_at = max(updated_at,?) WHERE id = ?
RETURNING traffic_used, traffic_limit,last_reset_at`, replay, now.Unix(), bytes, now.Unix(), id).Scan(&used, &limit, &lastReset)
		if err == sql.ErrNoRows {
			continue // user deleted meanwhile
		}
		if err != nil {
			return err
		}
		if (!replay || lastReset <= now.Unix()) && limit > 0 && used >= limit && used-bytes < limit {
			tx.crossed = true
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_daily (user_id, day, bytes) VALUES (?, ?, ?)
				ON CONFLICT (user_id, day) DO UPDATE SET bytes = bytes + excluded.bytes`, id, day, bytes); err != nil {
			return err
		}
		if detailed {
			if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_minutes (user_id, minute, up, down) VALUES (?, ?, ?, ?)
					ON CONFLICT (user_id, minute) DO UPDATE SET up = up + excluded.up, down = down + excluded.down`, id, minute, amount.Up, amount.Down); err != nil {
				return err
			}
		}
	}
	return nil
}

// RollTrafficPeriod retains samples already charged since local midnight.
// The guard protects a manual reset or period edit made after ListUsers.
func (s *Store) RollTrafficPeriod(ctx context.Context, u User, start, now time.Time) (int64, bool, error) {
	var used int64
	err := s.db.QueryRowContext(ctx, `UPDATE users SET traffic_used=(
 SELECT coalesce(sum(bytes),0) FROM traffic_daily WHERE user_id=? AND day>=? AND day<=?
 ),last_reset_at=?,updated_at=? WHERE id=? AND reset_period=? AND last_reset_at<? RETURNING traffic_used`,
		u.ID, start.Local().Format(time.DateOnly), now.Local().Format(time.DateOnly), start.Unix(), now.Unix(), u.ID, u.ResetPeriod, start.Unix()).Scan(&used)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	return used, err == nil, err
}

// ResetTraffic zeroes a user's counter (daily history stays).
func (s *Store) ResetTraffic(ctx context.Context, id int64, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET traffic_used = 0, last_reset_at = ?, updated_at = ? WHERE id = ?`,
		now.Unix(), now.Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ExtendAccess serializes the read and update so concurrent renewals stack.
func (s *Store) ExtendAccess(ctx context.Context, id int64, days int, now time.Time) (User, error) {
	var u User
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		u, err = scanWithAccess(s, tx.QueryRowContext(ctx, `SELECT `+accessColumns+` FROM users WHERE id=?`, id))
		if err != nil || u.ExpireAt == nil {
			return notFound(err)
		}
		from := *u.ExpireAt
		if from.Before(now) {
			from = now
		}
		next := from.AddDate(0, 0, days).UTC().Truncate(time.Second)
		if next.Year() > 9999 {
			return ErrExpiryRange
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET expire_at=?, updated_at=? WHERE id=?`, next.Unix(), now.Unix(), id); err != nil {
			return err
		}
		u.ExpireAt, u.UpdatedAt = &next, fromUnix(now.Unix())
		return nil
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

// SetExpire changes only the expiry of a user.
func (s *Store) SetExpire(ctx context.Context, id int64, expire *time.Time, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET expire_at = ?, updated_at = ? WHERE id = ?`,
		unixOrNull(expire), now.Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type DayTraffic struct {
	Day   string `json:"day"` // YYYY-MM-DD
	Bytes int64  `json:"bytes"`
}

// TrafficByDay sums traffic per day from `from` (YYYY-MM-DD) on; userID 0
// means all users.
func (s *Store) TrafficByDay(ctx context.Context, userID int64, from string) ([]DayTraffic, error) {
	q := `SELECT day, SUM(bytes) FROM traffic_daily WHERE day >= ?`
	args := []any{from}
	if userID != 0 {
		q += ` AND user_id = ?`
		args = append(args, userID)
	}
	rows, err := s.db.QueryContext(ctx, q+` GROUP BY day ORDER BY day`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DayTraffic{}
	for rows.Next() {
		var d DayTraffic
		if err := rows.Scan(&d.Day, &d.Bytes); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type MinuteTraffic struct {
	Minute int64 `json:"minute"`
	Up     int64 `json:"up"`
	Down   int64 `json:"down"`
}

// TrafficByMinute returns minute buckets in [from, end), in Unix seconds.
// As for TrafficByDay, userID 0 includes all users and archived traffic.
func (s *Store) TrafficByMinute(ctx context.Context, userID, from, end int64) ([]MinuteTraffic, error) {
	q := `SELECT minute, up, down FROM traffic_minutes
		WHERE user_id = ? AND minute >= ? AND minute < ? ORDER BY minute`
	args := []any{userID, from, end}
	if userID == 0 {
		q = `SELECT minute, SUM(up), SUM(down) FROM traffic_minutes
			WHERE minute >= ? AND minute < ? GROUP BY minute ORDER BY minute`
		args = []any{from, end}
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MinuteTraffic{}
	for rows.Next() {
		var p MinuteTraffic
		if err := rows.Scan(&p.Minute, &p.Up, &p.Down); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PruneTrafficMinutes enforces the seven-day fine-grained history window.
func (s *Store) PruneTrafficMinutes(ctx context.Context, before int64) error {
	return s.deleteBatches(ctx, `DELETE FROM traffic_minutes WHERE rowid IN (SELECT rowid FROM traffic_minutes WHERE minute < ? LIMIT ?)`, before)
}

// PruneTrafficDaily drops daily rows older than `before` (YYYY-MM-DD).
func (s *Store) PruneTrafficDaily(ctx context.Context, before string) error {
	return s.deleteBatches(ctx, `DELETE FROM traffic_daily WHERE rowid IN (SELECT rowid FROM traffic_daily WHERE day < ? LIMIT ?)`, before)
}

func (s *Store) CreateUser(ctx context.Context, f UserFields, subToken, uuid string, now time.Time) (User, error) {
	users, err := s.CreateUsers(ctx, []NewUser{{f, subToken, uuid}}, now)
	if err != nil {
		return User{}, err
	}
	return users[0], nil
}

func (s *Store) insertUser(ctx context.Context, tx *sql.Tx, f UserFields, subToken, uuid string, now time.Time) (User, error) {
	encryptedToken, err := s.cipher.encrypt("user subscription token", subToken)
	if err != nil {
		return User{}, err
	}
	encryptedUUID, err := s.cipher.encrypt("user UUID", uuid)
	if err != nil {
		return User{}, err
	}
	amneziaKey, err := s.cipher.encrypt("user Amnezia key", f.AmneziaKey)
	if err != nil {
		return User{}, err
	}
	saved, err := scanUser(s, tx.QueryRowContext(ctx, `INSERT INTO users
		(id, name, note, enabled, traffic_limit, speed_limit_mbps, quota_action, throttled_speed_mbps, reset_period, expire_at, sub_token, sub_token_hash, uuid, last_reset_at, created_at, updated_at, amnezia_key, sub_hidden)
		VALUES ((SELECT max(highest, coalesce((SELECT max(id) FROM users), 0)) + 1 FROM deleted_ids WHERE entity='users'),
			?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+userColumns,
		f.Name, f.Note, f.Enabled, f.TrafficLimit, f.SpeedLimitMbps, f.QuotaAction, f.ThrottledSpeedMbps, f.ResetPeriod, unixOrNull(f.ExpireAt), encryptedToken, s.cipher.tokenHash(subToken), encryptedUUID,
		now.Unix(), now.Unix(), now.Unix(), amneziaKey, idList(f.SubHidden)))
	if isUniqueViolation(err) {
		return User{}, ErrConflict
	}
	return saved, notFound(err)
}

// Single-field Telegram actions must not overwrite edits made in the web UI.
func (s *Store) SetUserEnabled(ctx context.Context, id int64, enabled bool, now time.Time) (User, error) {
	if _, err := s.db.ExecContext(ctx, "UPDATE users SET enabled=?,updated_at=? WHERE id=?", enabled, now.Unix(), id); err != nil {
		return User{}, err
	}
	return s.GetUser(ctx, id)
}

func (s *Store) ToggleUser(ctx context.Context, id int64, now time.Time) (bool, error) {
	var enabled bool
	err := s.db.QueryRowContext(ctx, `UPDATE users SET enabled=NOT enabled,updated_at=? WHERE id=? RETURNING enabled`, now.Unix(), id).Scan(&enabled)
	return enabled, notFound(err)
}

func (s *Store) SetUserTrafficLimit(ctx context.Context, id, limit int64, now time.Time) error {
	var saved int64
	return notFound(s.db.QueryRowContext(ctx, `UPDATE users SET traffic_limit=?,updated_at=? WHERE id=? RETURNING id`, limit, now.Unix(), id).Scan(&saved))
}

func (s *Store) UpdateUser(ctx context.Context, id int64, f UserFields, now time.Time) (User, error) {
	var saved User
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := s.updateUser(ctx, tx, id, f, now); err != nil {
			return err
		}
		var err error
		saved, err = s.setAccess(ctx, tx, id, f)
		return err
	})
	return saved, err
}

func (s *Store) updateUser(ctx context.Context, tx *sql.Tx, id int64, f UserFields, now time.Time) (User, error) {
	amneziaKey, err := s.cipher.encrypt("user Amnezia key", f.AmneziaKey)
	if err != nil {
		return User{}, err
	}
	saved, err := scanUser(s, tx.QueryRowContext(ctx, `UPDATE users SET
		name = ?, note = ?, enabled = CASE WHEN ? THEN enabled ELSE ? END, traffic_limit = ?, speed_limit_mbps = ?, quota_action = ?, throttled_speed_mbps = ?,
		reset_period = ?, expire_at = ?, amnezia_key = ?, sub_hidden = ?, updated_at = ?
		WHERE id = ? RETURNING `+userColumns,
		f.Name, f.Note, f.KeepEnabled, f.Enabled, f.TrafficLimit, f.SpeedLimitMbps, f.QuotaAction, f.ThrottledSpeedMbps, f.ResetPeriod, unixOrNull(f.ExpireAt), amneziaKey, idList(f.SubHidden), now.Unix(), id))
	if isUniqueViolation(err) {
		return User{}, ErrConflict
	}
	return saved, notFound(err)
}

// DeleteUser removes a user. Their daily traffic moves into the server
// total (user_id 0) so the server history survives deletion.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return s.DeleteNamedUser(ctx, id, "")
}

// DeleteNamedUser optionally checks the expected name in the delete transaction.
func (s *Store) DeleteNamedUser(ctx context.Context, id int64, expected string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ? AND (?='' OR name COLLATE BINARY=?)`, id, expected, expected)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_daily (user_id, day, bytes)
		SELECT 0, day, bytes FROM traffic_daily WHERE user_id = ? AND true
		ON CONFLICT (user_id, day) DO UPDATE SET bytes = bytes + excluded.bytes`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_daily WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_minutes (user_id, minute, up, down)
		SELECT 0, minute, up, down FROM traffic_minutes WHERE user_id = ? AND true
		ON CONFLICT (user_id, minute) DO UPDATE SET up = up + excluded.up, down = down + excluded.down`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_minutes WHERE user_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

type scanner interface{ Scan(dest ...any) error }

func scanUser(s *Store, row scanner, extra ...any) (User, error) {
	var u User
	var enabled, lastReset, created, updated int64
	var expire sql.NullInt64
	var hidden string
	args := []any{&u.ID, &u.Name, &u.Note, &enabled, &u.TrafficLimit, &u.TrafficUsed, &u.SpeedLimitMbps,
		&u.QuotaAction, &u.ThrottledSpeedMbps, &u.ResetPeriod, &expire, &u.SubToken, &u.UUID, &lastReset, &created, &updated, &u.AmneziaKey, &hidden}
	err := row.Scan(append(args, extra...)...)
	if err != nil {
		return User{}, err
	}
	if u.SubToken, err = s.cipher.decrypt("user subscription token", u.SubToken); err != nil {
		return User{}, err
	}
	if u.UUID, err = s.cipher.decrypt("user UUID", u.UUID); err != nil {
		return User{}, err
	}
	if u.AmneziaKey, err = s.cipher.decrypt("user Amnezia key", u.AmneziaKey); err != nil {
		return User{}, err
	}
	u.Enabled = enabled != 0
	if hidden != "" {
		json.Unmarshal([]byte(hidden), &u.SubHidden)
	}
	if expire.Valid {
		t := fromUnix(expire.Int64)
		u.ExpireAt = &t
	}
	u.LastResetAt, u.CreatedAt, u.UpdatedAt = fromUnix(lastReset), fromUnix(created), fromUnix(updated)
	return u, nil
}

func unixOrNull(t *time.Time) sql.NullInt64 {
	if t == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.Unix(), Valid: true}
}

// AddServerTraffic добавляет трафик, у которого нет пользователя панели
// (клиенты Amnezia без привязки), в общий трафик сервера (user_id 0).
func (s *Store) AddServerTraffic(ctx context.Context, bytes int64, now time.Time) error {
	day := now.Local().Format(time.DateOnly)
	_, err := s.db.ExecContext(ctx, `INSERT INTO traffic_daily (user_id, day, bytes) VALUES (0, ?, ?)
		ON CONFLICT (user_id, day) DO UPDATE SET bytes = bytes + excluded.bytes`, day, bytes)
	return err
}

// UserTraffic — трафик одного пользователя за период (UserID 0 — без
// пользователя: удалённые и клиенты Amnezia без привязки).
type UserTraffic struct {
	UserID int64
	Bytes  int64
}

// TrafficTop — трафик по пользователям с `from` (YYYY-MM-DD), больше всех первым.
func (s *Store) TrafficTop(ctx context.Context, from string) ([]UserTraffic, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, SUM(bytes) FROM traffic_daily WHERE day >= ?
		GROUP BY user_id ORDER BY 2 DESC`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserTraffic
	for rows.Next() {
		var t UserTraffic
		if err := rows.Scan(&t.UserID, &t.Bytes); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
