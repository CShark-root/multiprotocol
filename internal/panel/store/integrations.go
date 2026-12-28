package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

type APIToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	CIDR       string     `json:"cidr"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}

type TokenUse struct {
	TokenID int64     `json:"tokenId"`
	At      time.Time `json:"at"`
	IP      string    `json:"ip"`
	Method  string    `json:"method"`
	Path    string    `json:"path"`
	Status  int       `json:"status"`
}

type Webhook struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	Host          string     `json:"host"`
	Events        []string   `json:"events"`
	CreatedAt     time.Time  `json:"createdAt"`
	LastAttemptAt *time.Time `json:"lastAttemptAt"`
	LastStatus    int        `json:"lastStatus"`
	Pending       int        `json:"pending"`
}

type Integrations struct {
	Tokens   []APIToken `json:"tokens"`
	Usage    []TokenUse `json:"usage"`
	Webhooks []Webhook  `json:"webhooks"`
}

type IssuedSecret struct {
	ID     int64  `json:"id"`
	Secret string `json:"secret"`
}

type webhookDestination struct {
	URL    string
	Secret string
}

type Delivery struct {
	ID        int64
	WebhookID int64
	Attempts  int
	webhookDestination
	Event WebhookEvent
}
type WebhookEvent struct {
	ID     string    `json:"id"`
	Type   string    `json:"type"`
	At     time.Time `json:"at"`
	UserID int64     `json:"userId,omitempty"`
	Node   string    `json:"node,omitempty"`
	Core   string    `json:"core,omitempty"`
}

func (s *Store) CreateAPIToken(ctx context.Context, t APIToken) (IssuedSecret, error) {
	secret := "mp_" + rand.Text() + rand.Text()
	hash := sha256.Sum256([]byte(secret))
	res, err := s.db.ExecContext(ctx, `INSERT INTO integration_tokens(token_hash,name,scopes,cidr,expires_at,created_at)
 SELECT ?,?,?,?,?,? WHERE (SELECT COUNT(*) FROM integration_tokens)<64`, hash[:], t.Name, strings.Join(t.Scopes, ","), t.CIDR, unixOrNull(t.ExpiresAt), time.Now().Unix())
	return issued(res, err, secret)
}
func (s *Store) CreateWebhook(ctx context.Context, h Webhook, url string) (IssuedSecret, error) {
	secret := "wh_" + rand.Text() + rand.Text()
	raw, err := json.Marshal(webhookDestination{url, secret})
	if err != nil {
		return IssuedSecret{}, err
	}
	dest, err := s.cipher.encrypt("webhook", string(raw))
	if err != nil {
		return IssuedSecret{}, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO webhooks(name,host,destination,events,created_at)
 SELECT ?,?,?,?,? WHERE (SELECT COUNT(*) FROM webhooks)<8`, h.Name, h.Host, dest, ","+strings.Join(h.Events, ",")+",", time.Now().Unix())
	return issued(res, err, secret)
}
func issued(res sql.Result, err error, secret string) (IssuedSecret, error) {
	if isUniqueViolation(err) {
		return IssuedSecret{}, ErrConflict
	}
	if err != nil {
		return IssuedSecret{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return IssuedSecret{}, err
	}
	if n == 0 {
		return IssuedSecret{}, ErrConflict
	}
	id, err := res.LastInsertId()
	return IssuedSecret{id, secret}, err
}
func (s *Store) DeleteIntegration(ctx context.Context, id int64, webhook bool) error {
	query := "DELETE FROM integration_tokens WHERE id=?"
	if webhook {
		query = "DELETE FROM webhooks WHERE id=?"
	}
	res, err := s.db.ExecContext(ctx, query, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

const tokenCols = "id,name,scopes,cidr,expires_at,created_at,last_used_at"

func scanAPIToken(row interface{ Scan(...any) error }) (APIToken, error) {
	var t APIToken
	var created int64
	var used, expires sql.NullInt64
	var scopes string
	err := row.Scan(&t.ID, &t.Name, &scopes, &t.CIDR, &expires, &created, &used)
	if err != nil {
		return t, notFound(err)
	}
	t.CreatedAt = fromUnix(created)
	t.Scopes = strings.Split(scopes, ",")
	if expires.Valid {
		at := fromUnix(expires.Int64)
		t.ExpiresAt = &at
	}
	if used.Valid {
		at := fromUnix(used.Int64)
		t.LastUsedAt = &at
	}
	return t, nil
}
func (s *Store) FindAPIToken(ctx context.Context, secret string) (APIToken, error) {
	hash := sha256.Sum256([]byte(secret))
	return scanAPIToken(s.db.QueryRowContext(ctx, "SELECT "+tokenCols+" FROM integration_tokens WHERE token_hash=?", hash[:]))
}
func (s *Store) SaveTokenUse(ctx context.Context, v TokenUse) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO integration_usage(token_id,ts,ip,method,path,status) VALUES(?,?,?,?,?,?)", v.TokenID, v.At.Unix(), v.IP, v.Method, v.Path, v.Status); err != nil {
			return err
		}
		if v.Status >= 400 {
			return nil
		}
		_, err := tx.ExecContext(ctx, "UPDATE integration_tokens SET last_used_at=? WHERE id=?", v.At.Unix(), v.TokenID)
		return err
	})
}
func (s *Store) Integrations(ctx context.Context) (Integrations, error) {
	result := Integrations{[]APIToken{}, []TokenUse{}, []Webhook{}}
	rows, err := s.db.QueryContext(ctx, "SELECT "+tokenCols+" FROM integration_tokens ORDER BY id DESC")
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return result, err
		}
		result.Tokens = append(result.Tokens, t)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT id,name,host,events,created_at,last_attempt_at,last_status,
 (SELECT count(*) FROM webhook_queue WHERE webhook_id=webhooks.id) FROM webhooks ORDER BY id DESC`)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var h Webhook
		var created int64
		var last sql.NullInt64
		var ev string
		if err := rows.Scan(&h.ID, &h.Name, &h.Host, &ev, &created, &last, &h.LastStatus, &h.Pending); err != nil {
			return result, err
		}
		h.CreatedAt = fromUnix(created)
		if last.Valid {
			at := fromUnix(last.Int64)
			h.LastAttemptAt = &at
		}
		h.Events = strings.Split(strings.Trim(ev, ","), ",")
		result.Webhooks = append(result.Webhooks, h)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	rows, err = s.db.QueryContext(ctx, "SELECT token_id,ts,ip,method,path,status FROM integration_usage ORDER BY id DESC LIMIT 100")
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var u TokenUse
		var at int64
		if err := rows.Scan(&u.TokenID, &at, &u.IP, &u.Method, &u.Path, &u.Status); err != nil {
			return result, err
		}
		u.At = fromUnix(at)
		result.Usage = append(result.Usage, u)
	}
	return result, rows.Err()
}

func (s *Store) NextWebhook(ctx context.Context, now time.Time) (Delivery, error) {
	var d Delivery
	var timestamp int64
	var enc, resource string
	err := s.db.QueryRowContext(ctx, `SELECT q.id,q.webhook_id,q.attempts,q.delivery_id,q.type,q.ts,coalesce(q.user_id,0),h.destination,q.resource
 FROM webhook_queue q JOIN webhooks h ON h.id=q.webhook_id WHERE q.due<=? ORDER BY q.due,q.id LIMIT 1`, now.Unix()).Scan(
		&d.ID, &d.WebhookID, &d.Attempts, &d.Event.ID, &d.Event.Type, &timestamp, &d.Event.UserID, &enc, &resource)
	if err != nil {
		return d, notFound(err)
	}
	d.Event.At = fromUnix(timestamp)
	switch d.Event.Type {
	case "node.up", "node.down":
		d.Event.Node = resource
	case "core.up", "core.down":
		d.Event.Core = resource
	}
	decrypted, err := s.cipher.decrypt("webhook", enc)
	if err != nil {
		return d, err
	}
	err = json.Unmarshal([]byte(decrypted), &d.webhookDestination)
	return d, err
}

func (s *Store) FinishWebhook(ctx context.Context, d Delivery, status int, now time.Time, delay time.Duration) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE webhooks SET last_attempt_at=?,last_status=? WHERE id=?", now.Unix(), status, d.WebhookID); err != nil {
			return err
		}
		if delay > 0 {
			_, err := tx.ExecContext(ctx, "UPDATE webhook_queue SET attempts=attempts+1,due=? WHERE id=?", now.Add(delay).Unix(), d.ID)
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM webhook_queue WHERE id=?", d.ID)
		return err
	})
}
