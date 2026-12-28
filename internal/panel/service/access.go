package service

import (
	"context"
	"crypto/rand"
	"strings"
	"unicode"
	"unicode/utf8"

	"panel/internal/panel/store"
	"panel/internal/panel/validate"
)

func validateIDs(field string, ids []int64, limit int) error {
	if len(ids) > limit {
		return validate.Fail(field, "too many entries")
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return validate.Fail(field, "expected distinct positive identifiers")
		}
		seen[id] = true
	}
	return nil
}

// Validate and insert the whole batch before notifying any running core.
func (s *Users) CreateBatch(ctx context.Context, adminID int64, names []string, in UserInput) ([]store.User, error) {
	if len(names) < 1 || len(names) > 200 {
		return nil, validate.Fail("names", "provide 1 to 200 names")
	}
	if in.AmneziaKey != "" {
		return nil, validate.Fail("amneziaKey", "cannot share a private key across users")
	}
	inputs := make([]store.NewUser, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		in.Name = name
		f, err := in.normalize()
		if err != nil {
			return nil, err
		}
		// Match the SQLite NOCASE collation and the UI (ASCII case folding only).
		key := strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 'a' - 'A'
			}
			return r
		}, f.Name)
		if seen[key] {
			return nil, validate.Fail("names", "duplicate user names")
		}
		seen[key] = true
		inputs = append(inputs, store.NewUser{Fields: f, SubToken: rand.Text(), UUID: NewUUID()})
	}
	users, err := s.store.CreateUsers(ctx, inputs, s.now())
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(users))
	for i, u := range users {
		ids[i] = u.ID
	}
	writeAudit(ctx, s.store, s.now(), adminID, "user.batch", "user", 0, map[string]any{"ids": ids, "groupIds": in.GroupIDs})
	s.changed()
	return users, nil
}
func (s *Users) SaveGroup(ctx context.Context, adminID, id int64, name string, inboundIDs []int64) (store.AccessGroup, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return store.AccessGroup{}, validate.Fail("name", "expected 1 to 64 characters")
	}
	if err := validateIDs("inboundIds", inboundIDs, 500); err != nil {
		return store.AccessGroup{}, err
	}
	g, err := s.store.SaveAccessGroup(ctx, id, name, inboundIDs)
	if err == nil {
		action := "group.update"
		if id == 0 {
			action = "group.create"
		}
		writeAudit(ctx, s.store, s.now(), adminID, action, "group", g.ID, g)
		s.changed()
	}
	return g, err
}
func (s *Users) DeleteGroup(ctx context.Context, adminID, id int64) error {
	if err := s.store.DeleteAccessGroup(ctx, id); err != nil {
		return err
	}
	writeAudit(ctx, s.store, s.now(), adminID, "group.delete", "group", id, nil)
	s.changed()
	return nil
}
func (s *Users) ChangeMembers(ctx context.Context, adminID, id int64, ids []int64, action string) error {
	if action != "add" && action != "remove" {
		return validate.Fail("action", "expected add or remove")
	}
	if len(ids) == 0 {
		return validate.Fail("userIds", "no users selected")
	}
	if err := validateIDs("userIds", ids, 2000); err != nil {
		return err
	}
	if err := s.store.ChangeMembers(ctx, id, ids, action == "add"); err != nil {
		return err
	}
	writeAudit(ctx, s.store, s.now(), adminID, "group."+action, "group", id, map[string]any{"userIds": ids})
	s.changed()
	return nil
}
