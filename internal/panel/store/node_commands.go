package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

func (s *Store) QueueNodeCommand(ctx context.Context, id int64, cmd string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO node_commands(node_id, command, receipt) VALUES(?,?,?) ON CONFLICT(node_id, command) DO NOTHING`, id, cmd, rand.Text())
	return err
}

func (s *Store) AckNodeCommand(ctx context.Context, id int64, receipt string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM node_commands WHERE node_id=? AND receipt=?`, id, receipt)
	return err
}

func (s *Store) NextNodeCommand(ctx context.Context, id int64) (cmd, receipt string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT command, receipt FROM node_commands WHERE node_id=? ORDER BY id LIMIT 1`, id).Scan(&cmd, &receipt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}
