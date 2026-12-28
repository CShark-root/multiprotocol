package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// DeviceInfo contains client-reported hints, never credentials or raw HWIDs.
type DeviceInfo struct {
	Compatibility string `json:"compatibility,omitempty"`
	App           string `json:"app,omitempty"`
	OS            string `json:"os,omitempty"`
	Model         string `json:"model,omitempty"`
	Core          string `json:"core,omitempty"`
	Identified    bool   `json:"identified"`
}
type Device struct {
	ID int64 `json:"id"`
	DeviceInfo
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	Trusted   bool      `json:"trusted"`
}
type DeviceList struct {
	Devices []Device `json:"devices"`
	Limit   int      `json:"limit"`
}
type DeviceAlert struct{ Count, Limit int }

const deviceWindow = 30 * 24 * time.Hour

// Called inside the fetch transaction, after its first write. The uniqueness
// check is serialized with updates even for concurrent subscription requests.
func (s *Store) recordDevice(ctx context.Context, tx *sql.Tx, userID int64, hwid, client string, now time.Time) (*DeviceAlert, error) {
	fingerprint := s.cipher.tokenHash(fmt.Sprintf("device\x00%d\x00%s", userID, hwid))
	if _, err := tx.ExecContext(ctx, "DELETE FROM subscription_devices WHERE user_id=? AND last_seen<?", userID, now.Add(-deviceWindow).Unix()); err != nil {
		return nil, err
	}
	r, err := tx.ExecContext(ctx, "UPDATE subscription_devices SET last_seen=?,client=? WHERE user_id=? AND fingerprint=?", now.Unix(), client, userID, fingerprint)
	if err != nil {
		return nil, err
	}
	if n, err := r.RowsAffected(); err != nil || n != 0 {
		return nil, err
	}
	var a DeviceAlert
	var recent int
	err = tx.QueryRowContext(ctx, `SELECT count(*),count(CASE WHEN first_seen>? THEN 1 END),
 coalesce((SELECT soft_limit FROM device_limits WHERE user_id=?),0)
 FROM subscription_devices WHERE user_id=?`, now.Add(-time.Hour).Unix(), userID, userID).Scan(&a.Count, &recent, &a.Limit)
	if err != nil {
		return nil, err
	}
	// A leaked link must not grow the database or spam Telegram without bound.
	if a.Count >= 64 {
		return nil, nil
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO subscription_devices(user_id,fingerprint,first_seen,last_seen,client) VALUES(?,?,?,?,?)`, userID, fingerprint, now.Unix(), now.Unix(), client); err != nil {
		return nil, err
	}
	a.Count++
	if recent >= 5 {
		return nil, nil
	}
	return &a, nil
}

func (s *Store) Devices(ctx context.Context, userID int64, now time.Time) (DeviceList, error) {
	d := DeviceList{Devices: []Device{}}
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(soft_limit,0) FROM users LEFT JOIN device_limits ON users.id=device_limits.user_id WHERE users.id=?`, userID).Scan(&d.Limit); err != nil {
		return d, notFound(err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,first_seen,last_seen,client,trusted FROM subscription_devices WHERE user_id=? AND last_seen>=? ORDER BY last_seen DESC,id DESC`, userID, now.Add(-deviceWindow).Unix())
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var item Device
		var raw string
		var first, last int64
		if err := rows.Scan(&item.ID, &first, &last, &raw, &item.Trusted); err != nil {
			return d, err
		}
		if err := json.Unmarshal([]byte(raw), &item.DeviceInfo); err != nil {
			return d, err
		}
		item.FirstSeen, item.LastSeen = fromUnix(first), fromUnix(last)
		d.Devices = append(d.Devices, item)
	}
	return d, rows.Err()
}

func (s *Store) SetDeviceLimit(ctx context.Context, userID int64, limit int) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO device_limits(user_id,soft_limit) VALUES(?,?) ON CONFLICT(user_id) DO UPDATE SET soft_limit=excluded.soft_limit`, userID, limit)
	return err
}
func (s *Store) TrustDevice(ctx context.Context, userID, id int64, trusted bool) error {
	r, err := s.db.ExecContext(ctx, "UPDATE subscription_devices SET trusted=? WHERE user_id=? AND id=?", trusted, userID, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
