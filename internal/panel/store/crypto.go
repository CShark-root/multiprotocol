package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	masterKeyFile        = "master.key"
	encryptedPrefix      = "mpenc1:"
	encryptionCheckKey   = "encryption_check"
	encryptionCheckValue = "MultiProtocol encrypted store v1"
)

type secretCipher struct {
	key []byte
}

func loadSecretCipher(dbPath string) (*secretCipher, error) {
	path := filepath.Join(filepath.Dir(dbPath), masterKeyFile)
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			key, err = os.ReadFile(path)
		} else if err == nil {
			_, err = f.Write(key)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			return nil, fmt.Errorf("create encryption key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("read encryption key: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%s: expected 32 bytes, got %d", path, len(key))
	}
	return &secretCipher{key: key}, nil
}

func (c *secretCipher) encrypt(context, plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, encryptedPrefix) {
		return plain, nil
	}
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	out := gcm.Seal(nonce, nonce, []byte(plain), []byte(context))
	return encryptedPrefix + base64.RawStdEncoding.EncodeToString(out), nil
}

func (c *secretCipher) decrypt(context, stored string) (string, error) {
	if stored == "" || !strings.HasPrefix(stored, encryptedPrefix) {
		return stored, nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, encryptedPrefix))
	if err != nil {
		return "", fmt.Errorf("decode encrypted %s: %w", context, err)
	}
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("encrypted %s is too short", context)
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(context))
	if err != nil {
		return "", fmt.Errorf("decrypt %s: %w", context, err)
	}
	return string(plain), nil
}

func (c *secretCipher) tokenHash(token string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte("user subscription token\x00" + token))
	return base64.RawStdEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Store) encryptExisting(ctx context.Context) (bool, error) {
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var check string
		err := tx.QueryRowContext(ctx, `SELECT value_json FROM settings WHERE key = ?`, encryptionCheckKey).Scan(&check)
		if errors.Is(err, sql.ErrNoRows) {
			check, err = s.cipher.encrypt("settings", encryptionCheckValue)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value_json) VALUES (?, ?)`, encryptionCheckKey, check); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			check, err = s.cipher.decrypt("settings", check)
			if err != nil || check != encryptionCheckValue {
				return errors.New("encryption key does not match this database")
			}
		}
		for _, table := range []struct {
			name, value, purpose string
		}{
			{"settings", "value_json", "settings"},
			{"inbounds", "settings_json", "inbound settings"},
			{"audit_log", "diff_json", "audit diff"},
			{"admins", "totp_secret", "admin TOTP secret"},
		} {
			// Only fixed table and column names from the list above enter SQL.
			query := fmt.Sprintf("SELECT rowid, %s FROM %s WHERE %[1]s <> '' AND %[1]s NOT GLOB ?1", table.value, table.name)
			update := fmt.Sprintf("UPDATE %s SET %s = ? WHERE rowid = ?", table.name, table.value)
			err := migrateSecretRows(ctx, tx, query, func(rows *sql.Rows, id *int64, value *string) error {
				return rows.Scan(id, value)
			}, func(id int64, value string) error {
				encrypted, err := s.cipher.encrypt(table.purpose, value)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, update, encrypted, id); err != nil {
					return err
				}
				changed = true
				return nil
			})
			if err != nil {
				return err
			}
		}

		type userSecrets struct{ token, uuid, amnezia string }
		return migrateSecretRows(ctx, tx, `SELECT id, sub_token, uuid, COALESCE(amnezia_key, '') FROM users
			WHERE (sub_token_hash IS NULL OR sub_token NOT GLOB ?1 OR uuid NOT GLOB ?1
			OR (amnezia_key <> '' AND amnezia_key NOT GLOB ?1))`, func(rows *sql.Rows, id *int64, u *userSecrets) error {
			return rows.Scan(id, &u.token, &u.uuid, &u.amnezia)
		}, func(id int64, u userSecrets) error {
			plainToken, err := s.cipher.decrypt("user subscription token", u.token)
			if err != nil {
				return err
			}
			token, err := s.cipher.encrypt("user subscription token", plainToken)
			if err != nil {
				return err
			}
			uuid, err := s.cipher.encrypt("user UUID", u.uuid)
			if err != nil {
				return err
			}
			amnezia, err := s.cipher.encrypt("user Amnezia key", u.amnezia)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET sub_token = ?, sub_token_hash = ?, uuid = ?, amnezia_key = ? WHERE id = ?`,
				token, s.cipher.tokenHash(plainToken), uuid, amnezia, id); err != nil {
				return err
			}
			changed = true
			return nil
		})
	})
	return changed, err
}

// Bound the working set on the first startup of a legacy database. Close the
// reader before updating rows and retain the original all-or-nothing transaction.
// These tables have stable rowids for the duration of this transaction.
func migrateSecretRows[T any](ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows, *int64, *T) error, apply func(int64, T) error) error {
	const batchSize = 128
	type entry struct {
		id    int64
		value T
	}
	var last int64
	batch := make([]entry, 0, batchSize)
	for {
		args := []any{encryptedPrefix + "*"}
		q := query
		if len(batch) > 0 {
			q += " AND rowid > ?2"
			args = append(args, last)
			clear(batch)
			batch = batch[:0]
		}
		rows, err := tx.QueryContext(ctx, q+" ORDER BY rowid LIMIT ?", append(args, batchSize)...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e entry
			if err := scan(rows, &e.id, &e.value); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, e)
		}
		if err := errors.Join(rows.Close(), rows.Err()); err != nil {
			return err
		}
		for _, e := range batch {
			if err := apply(e.id, e.value); err != nil {
				return err
			}
			last = e.id
		}
		if len(batch) < batchSize {
			return nil
		}
	}
}
