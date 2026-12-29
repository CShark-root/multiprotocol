package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// SQLite lower() only handles ASCII. Keep literal substring search for notes
// in any language, including % and _ characters.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("panel_lower", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		s, _ := args[0].(string)
		return strings.ToLower(s), nil
	})
}

type UserFilter struct {
	Page, Limit    int
	Search, Status string
	Group          int64 // 0 = all, -1 = no group
	Online         []int64
}

type UserPage struct {
	Items            []User
	Page, Total, All int
}

func (s *Store) UserPage(ctx context.Context, f UserFilter, now time.Time) (UserPage, error) {
	p := UserPage{Items: []User{}}
	var conditions []string
	var args []any
	if q := strings.ToLower(strings.TrimSpace(f.Search)); q != "" {
		conditions = append(conditions, "(instr(panel_lower(name), ?) > 0 OR instr(panel_lower(note), ?) > 0)")
		args = append(args, q, q)
	}
	if f.Group == -1 {
		conditions = append(conditions, "NOT EXISTS (SELECT 1 FROM access_members WHERE user_id=users.id)")
	} else if f.Group > 0 {
		conditions = append(conditions, "id IN (SELECT user_id FROM access_members WHERE group_id=?)")
		args = append(args, f.Group)
	}
	if f.Status == "online" {
		if len(f.Online) == 0 {
			conditions = append(conditions, "0")
		} else {
			conditions = append(conditions, "id IN (SELECT value FROM json_each(?))")
			args = append(args, idList(f.Online))
		}
	} else if f.Status != "" {
		// Match service.StatusOf, including disabled/expired precedence.
		conditions = append(conditions, `CASE WHEN enabled=0 THEN 'disabled'
    WHEN expire_at<=? THEN 'expired'
    WHEN traffic_limit>0 AND traffic_used>=traffic_limit THEN
     CASE WHEN quota_action='throttle' THEN 'throttled' ELSE 'limited' END
    ELSE 'active' END = ?`)
		args = append(args, now.Unix(), f.Status)
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}
	// Count and load from the same snapshot. Limit IDs before expanding access
	// groups and decrypting credentials, even when skipping many pages.
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&p.All); err != nil {
			return err
		}
		p.Total = p.All
		if where != "" {
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM users"+where, args...).Scan(&p.Total); err != nil {
				return err
			}
		}
		if f.Limit < 1 || f.Limit > 100 {
			f.Limit = 20
		}
		p.Page = max(1, min(f.Page, (p.Total+f.Limit-1)/f.Limit))
		if p.Total == 0 {
			return nil
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+accessColumns+" FROM users WHERE id IN (SELECT id FROM users"+where+" ORDER BY id LIMIT ? OFFSET ?) ORDER BY id", append(args, f.Limit, (p.Page-1)*f.Limit)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			u, err := scanWithAccess(s, rows)
			if err != nil {
				return err
			}
			p.Items = append(p.Items, u)
		}
		return rows.Err()
	})
	return p, err
}

// UserSummaries reads only the fields used by the dashboard and Amnezia.
// Neither subscription credentials nor access lists are needed here.
func (s *Store) UserSummaries(ctx context.Context, visit func(User)) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,enabled,traffic_limit,traffic_used,quota_action,expire_at FROM users ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u User
		var expiry sql.NullInt64
		if err := rows.Scan(&u.ID, &u.Name, &u.Enabled, &u.TrafficLimit, &u.TrafficUsed, &u.QuotaAction, &expiry); err != nil {
			return err
		}
		if expiry.Valid {
			v := fromUnix(expiry.Int64)
			u.ExpireAt = &v
		}
		visit(u)
	}
	return rows.Err()
}

type UserDirectoryEntry struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	GroupIDs []int64 `json:"groupIds"`
}

// Bulk operations need all names and memberships, never subscription secrets.
func (s *Store) UserDirectory(ctx context.Context) ([]UserDirectoryEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,(SELECT json_group_array(group_id) FROM access_members WHERE user_id=users.id) FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserDirectoryEntry{}
	for rows.Next() {
		var u UserDirectoryEntry
		var ids string
		if err := rows.Scan(&u.ID, &u.Name, &ids); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(ids), &u.GroupIDs); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
