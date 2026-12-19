package store

import (
	"context"
	"database/sql"
	"time"
)

// Node — другой наш сервер с агентом.
type Node struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Host      string     `json:"host"` // адрес для ссылок клиентов
	CreatedAt time.Time  `json:"createdAt"`
	LastSeen  time.Time  `json:"lastSeen"`
	PaidUntil *time.Time `json:"paidUntil"` // до какого дня оплачен VPS
	Price     string     `json:"price"`
}

const nodeColumns = `id, name, host, created_at, last_seen, paid_until, price`

func scanNode(row scanner) (Node, error) {
	var n Node
	var created, seen, paid int64
	if err := row.Scan(&n.ID, &n.Name, &n.Host, &created, &seen, &paid, &n.Price); err != nil {
		return Node{}, err
	}
	n.CreatedAt = fromUnix(created)
	if seen > 0 {
		n.LastSeen = fromUnix(seen)
	}
	if paid > 0 {
		t := fromUnix(paid)
		n.PaidUntil = &t
	}
	return n, nil
}

func (s *Store) ListNodes(ctx context.Context) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeColumns+` FROM nodes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) GetNode(ctx context.Context, id int64) (Node, error) {
	n, err := scanNode(s.db.QueryRowContext(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE id = ?`, id))
	return n, notFound(err)
}

// NodeByToken ищет узел по хэшу его токена.
func (s *Store) NodeByToken(ctx context.Context, tokenHash string) (Node, error) {
	n, err := scanNode(s.db.QueryRowContext(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE token_hash = ?`, tokenHash))
	return n, notFound(err)
}

func (s *Store) CreateNode(ctx context.Context, name, host, tokenHash string, now time.Time) (Node, error) {
	saved, err := scanNode(s.db.QueryRowContext(ctx, `INSERT INTO nodes (id, name, host, token_hash, created_at)
		VALUES ((SELECT max(highest, coalesce((SELECT max(id) FROM nodes), 0)) + 1 FROM deleted_ids WHERE entity='nodes'),
			?, ?, ?, ?) RETURNING `+nodeColumns,
		name, host, tokenHash, now.Unix()))
	return saved, notFound(err)
}

func (s *Store) UpdateNode(ctx context.Context, id int64, name, host string) (Node, error) {
	saved, err := scanNode(s.db.QueryRowContext(ctx, `UPDATE nodes SET name = ?, host = ? WHERE id = ? RETURNING `+nodeColumns, name, host, id))
	return saved, notFound(err)
}

func (s *Store) SetNodeToken(ctx context.Context, id int64, tokenHash string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var saved int64
		if err := tx.QueryRowContext(ctx, `UPDATE nodes SET token_hash=?, last_seen=0 WHERE id=? RETURNING id`, tokenHash, id).Scan(&saved); err != nil {
			return notFound(err)
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM node_commands WHERE node_id=?`, id)
		return err
	})
}

func (s *Store) TouchNode(ctx context.Context, id int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET last_seen = ? WHERE id = ?`, now.Unix(), id)
	return err
}

// DeleteNode удаляет узел вместе с его подключениями.
func (s *Store) DeleteNode(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM inbounds WHERE node_id = ?`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// WithNodeHosts подставляет адрес узла в подключения других серверов, у
// которых свой адрес не задан: ссылки клиентов ведут на нужный сервер.
func (s *Store) WithNodeHosts(ctx context.Context, list []Inbound) ([]Inbound, error) {
	nodes, err := s.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	host := map[int64]string{}
	for _, n := range nodes {
		host[n.ID] = n.Host
	}
	out := list[:0]
	for _, ib := range list {
		if ib.NodeID > 0 {
			addr, exists := host[ib.NodeID]
			if !exists {
				continue
			}
			if ib.Address == "" {
				ib.Address = addr
			}
			if ib.Address == "" {
				continue
			}
		}
		out = append(out, ib)
	}
	return out, nil
}

// SetNodeBilling задаёт оплату VPS (paidUntil nil — не задано).
func (s *Store) SetNodeBilling(ctx context.Context, id int64, paidUntil *time.Time, price string) error {
	var p int64
	if paidUntil != nil {
		p = paidUntil.Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET paid_until = ?, price = ? WHERE id = ?`, p, price, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordNodeTraffic commits the receipt and counters together, including across panel restarts.
func (s *Store) RecordNodeTraffic(ctx context.Context, id int64, batch string, amounts map[int64]TrafficAmount, now time.Time, detailed bool) (bool, error) {
	var accepted bool
	err := s.inTrafficTx(ctx, func(tx *trafficTx) error {
		result, err := tx.ExecContext(ctx, `UPDATE nodes SET last_traffic_id = ?
			WHERE id = ? AND (last_traffic_id <> ? OR ? = '')`, batch, id, batch, batch)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil || rows == 0 {
			return err
		}
		accepted = true
		return addTrafficSample(ctx, tx, amounts, now, detailed)
	})
	return accepted && err == nil, err
}
