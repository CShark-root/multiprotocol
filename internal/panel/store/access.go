package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"
)

// A group with no inbounds grants nothing. No groups keeps legacy users unrestricted.
// Fetch the memberships and their effective union in the same SQLite snapshot as the credentials.
const accessColumns = userColumns + `,
 (SELECT json_group_array(group_id) FROM access_members WHERE user_id=users.id),
 (SELECT json_group_array(DISTINCT gi.inbound_id) FROM access_members m JOIN group_inbounds gi ON gi.group_id=m.group_id WHERE m.user_id=users.id),
 (SELECT json_group_array(inbound_id) FROM denied_inbounds WHERE user_id=users.id)`

func scanWithAccess(s *Store, row scanner) (User, error) {
	var groups, allowed, denied string
	u, err := scanUser(s, row, &groups, &allowed, &denied)
	if err != nil {
		return User{}, err
	}
	for _, p := range []struct {
		raw  string
		dest *[]int64
	}{{groups, &u.GroupIDs}, {allowed, &u.AllowedInboundIDs}, {denied, &u.DeniedInboundIDs}} {
		if p.raw == "[]" {
			continue
		}
		if err = json.Unmarshal([]byte(p.raw), p.dest); err != nil {
			return User{}, err
		}
		slices.Sort(*p.dest)
	}
	return u, nil
}
func (u User) CanAccess(inboundID int64) bool {
	return (len(u.GroupIDs) == 0 || slices.Contains(u.AllowedInboundIDs, inboundID)) && !slices.Contains(u.DeniedInboundIDs, inboundID)
}

type NewUser struct {
	Fields         UserFields
	SubToken, UUID string
}

func (s *Store) CreateUsers(ctx context.Context, inputs []NewUser, now time.Time) ([]User, error) {
	users := make([]User, 0, len(inputs))
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, in := range inputs {
			u, err := s.insertUser(ctx, tx, in.Fields, in.SubToken, in.UUID, now)
			if err != nil {
				return err
			}
			if len(in.Fields.GroupIDs)+len(in.Fields.DeniedInboundIDs) > 0 {
				u, err = s.setAccess(ctx, tx, u.ID, in.Fields)
				if err != nil {
					return err
				}
			}
			users = append(users, u)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return users, nil
}

// Preserve omitted fields on edits by older clients. An explicit [] clears the selection.
func (s *Store) setAccess(ctx context.Context, tx *sql.Tx, id int64, f UserFields) (User, error) {
	for _, part := range []struct {
		ids           []int64
		clear, insert string
	}{
		{f.GroupIDs, "DELETE FROM access_members WHERE user_id=?", "INSERT INTO access_members SELECT ?,id FROM access_groups WHERE id IN (SELECT value FROM json_each(?))"},
		{f.DeniedInboundIDs, "DELETE FROM denied_inbounds WHERE user_id=?", "INSERT INTO denied_inbounds SELECT ?,id FROM inbounds WHERE id IN (SELECT value FROM json_each(?))"},
	} {
		if part.ids == nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, part.clear, id); err != nil {
			return User{}, err
		}
		if err := insertIDs(ctx, tx, part.insert, id, part.ids); err != nil {
			return User{}, err
		}
	}
	return scanWithAccess(s, tx.QueryRowContext(ctx, "SELECT "+accessColumns+" FROM users WHERE id=?", id))
}
func insertIDs(ctx context.Context, tx *sql.Tx, query string, id int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	res, err := tx.ExecContext(ctx, query, id, idList(ids))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return ErrNotFound
	}
	return nil
}

type AccessGroup struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	InboundIDs  []int64 `json:"inboundIds"`
	MemberCount int     `json:"memberCount"`
}

const groupColumns = `SELECT id,name,(SELECT json_group_array(inbound_id) FROM group_inbounds WHERE group_id=g.id),
 (SELECT count(*) FROM access_members WHERE group_id=g.id) FROM access_groups g`

func scanGroup(row scanner) (AccessGroup, error) {
	var g AccessGroup
	var ids string
	if err := row.Scan(&g.ID, &g.Name, &ids, &g.MemberCount); err != nil {
		return g, notFound(err)
	}
	err := json.Unmarshal([]byte(ids), &g.InboundIDs)
	return g, err
}
func (s *Store) AccessGroups(ctx context.Context) ([]AccessGroup, error) {
	rows, err := s.db.QueryContext(ctx, groupColumns+" ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []AccessGroup{}
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}
func (s *Store) SaveAccessGroup(ctx context.Context, id int64, name string, ids []int64) (AccessGroup, error) {
	var g AccessGroup
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		if id == 0 {
			err = tx.QueryRowContext(ctx, "INSERT INTO access_groups(name) VALUES(?) RETURNING id", name).Scan(&id)
		} else {
			err = tx.QueryRowContext(ctx, "UPDATE access_groups SET name=? WHERE id=? RETURNING id", name, id).Scan(&id)
		}
		if isUniqueViolation(err) {
			return ErrConflict
		}
		if err != nil {
			return notFound(err)
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM group_inbounds WHERE group_id=?", id); err != nil {
			return err
		}
		if err = insertIDs(ctx, tx, "INSERT INTO group_inbounds SELECT ?,id FROM inbounds WHERE id IN (SELECT value FROM json_each(?))", id, ids); err != nil {
			return err
		}
		g, err = scanGroup(tx.QueryRowContext(ctx, groupColumns+" WHERE id=?", id))
		return err
	})
	return g, err
}
func (s *Store) DeleteAccessGroup(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM access_members WHERE group_id=?", id).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return ErrConflict
		}
		return notFound(tx.QueryRowContext(ctx, "DELETE FROM access_groups WHERE id=? RETURNING id", id).Scan(&id))
	})
}
func (s *Store) ChangeMembers(ctx context.Context, id int64, ids []int64, add bool) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM access_groups WHERE id=?", id).Scan(&exists); err != nil {
			return notFound(err)
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM users WHERE id IN (SELECT value FROM json_each(?))", idList(ids)).Scan(&count); err != nil {
			return err
		}
		if count != len(ids) {
			return ErrNotFound
		}
		if add {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO access_members SELECT value,? FROM json_each(?)", id, idList(ids)); err != nil {
				return err
			}
			var over bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM access_members WHERE user_id IN (SELECT value FROM json_each(?)) GROUP BY user_id HAVING count(*)>100)", idList(ids)).Scan(&over); err != nil {
				return err
			}
			if over {
				return ErrConflict
			}
			return nil
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM access_members WHERE group_id=? AND user_id IN (SELECT value FROM json_each(?))", id, idList(ids))
		return err
	})
}
