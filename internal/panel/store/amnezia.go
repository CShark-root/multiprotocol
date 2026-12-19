package store

import (
	"context"
	"database/sql"
	"time"
)

// AmneziaLink — клиент AmneziaWG, привязанный к пользователю панели.
type AmneziaLink struct {
	Container string `json:"container"`
	Key       string `json:"key"`
	UserID    int64  `json:"userId"`
	Rx        int64  `json:"-"`
	Tx        int64  `json:"-"`
}

func (s *Store) ListAmneziaLinks(ctx context.Context) ([]AmneziaLink, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT container, key, user_id, rx, tx FROM amnezia_links ORDER BY container, key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AmneziaLink{}
	for rows.Next() {
		var l AmneziaLink
		if err := rows.Scan(&l.Container, &l.Key, &l.UserID, &l.Rx, &l.Tx); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LinkAmnezia привязывает клиента к пользователю (userID 0 — отвязывает).
// Счётчики начинаются заново: прошлый трафик клиента пользователю не засчитывается.
func (s *Store) LinkAmnezia(ctx context.Context, container, key string, userID int64) error {
	if userID == 0 {
		_, err := s.db.ExecContext(ctx, `DELETE FROM amnezia_links WHERE container = ? AND key = ?`, container, key)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO amnezia_links (container, key, user_id) VALUES (?, ?, ?)
		ON CONFLICT (container, key) DO UPDATE SET user_id = excluded.user_id, rx = -1, tx = -1`, container, key, userID)
	return err
}

// SaveAmneziaClient links a newly created peer and updates only its user's
// key. Do not write a stale copy of the user's quotas or other settings.
func (s *Store) SaveAmneziaClient(ctx context.Context, container, key string, userID int64, vpnKey string, now time.Time) error {
	encrypted, err := s.cipher.encrypt("user Amnezia key", vpnKey)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE users SET amnezia_key=?,updated_at=? WHERE id=?`, encrypted, now.Unix(), userID)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO amnezia_links(container,key,user_id,rx,tx) VALUES(?,?,?,0,0)`, container, key, userID)
		return err
	})
}

// RecordAmneziaTraffic advances the baseline and charges the corresponding
// user in one transaction. Ignore peers reassigned during collection.
func (s *Store) RecordAmneziaTraffic(ctx context.Context, links []AmneziaLink, now time.Time, detailed bool) error {
	if len(links) == 0 {
		return nil
	}
	return s.inTrafficTx(ctx, func(tx *trafficTx) error {
		amounts := make(map[int64]TrafficAmount)
		for _, link := range links {
			var rx, txBytes int64
			err := tx.QueryRowContext(ctx, `SELECT rx, tx FROM amnezia_links WHERE container=? AND key=? AND user_id=?`,
				link.Container, link.Key, link.UserID).Scan(&rx, &txBytes)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return err
			}
			if rx == link.Rx && txBytes == link.Tx {
				continue
			}
			if rx >= 0 && txBytes >= 0 {
				amount := amounts[link.UserID]
				amount.Up += CounterGrowth(rx, link.Rx)
				amount.Down += CounterGrowth(txBytes, link.Tx)
				amounts[link.UserID] = amount
			}
			if _, err := tx.ExecContext(ctx, `UPDATE amnezia_links SET rx=?, tx=? WHERE container=? AND key=?`,
				link.Rx, link.Tx, link.Container, link.Key); err != nil {
				return err
			}
		}
		return addTrafficSample(ctx, tx, amounts, now, detailed)
	})
}

// CounterGrowth handles a counter reset after a container restart.
func CounterGrowth(previous, current int64) int64 {
	if current < previous {
		return current
	}
	return current - previous
}
