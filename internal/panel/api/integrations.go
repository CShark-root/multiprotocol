package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"panel/internal/panel/routing"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
)

var scopes = []string{"users:read", "users:write", "users:delete", "users:links"}
var hookTypes = []string{"user.created", "user.updated", "user.deleted", service.EventUserLimited, service.EventUserThrottled, service.EventUserExpired, service.EventUserRestored, service.EventUserDevice, service.EventCoreDown, service.EventCoreUp, service.EventNodeDown, service.EventNodeUp}

func validIntegration(name string, selected, options []string) bool {
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 || len(selected) == 0 || len(selected) > len(options) {
		return false
	}
	for i, item := range selected {
		if !slices.Contains(options, item) || slices.Contains(selected[:i], item) {
			return false
		}
	}
	return true
}

func (s *server) integrationRoutes(r chi.Router) {
	r.Get("/integrations", func(w http.ResponseWriter, r *http.Request) {
		data, err := s.Store.Integrations(r.Context())
		if err != nil {
			s.handleError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, data)
	})
	r.Post("/integrations/tokens", s.issueToken)
	r.Post("/integrations/webhooks", s.issueWebhook)
	r.Delete("/integrations/tokens/{id}", s.revokeIntegration(false))
	r.Delete("/integrations/webhooks/{id}", s.revokeIntegration(true))
}

func (s *server) logIntegration(r *http.Request, action string, id int64) {
	ctx := r.Context()
	if err := s.Store.AddAudit(ctx, store.AuditEntry{AdminID: adminFrom(ctx).ID, Action: action, TargetType: "integration", TargetID: strconv.FormatInt(id, 10)}, time.Now()); err != nil {
		s.Logger.Warn("integration audit failed", "err", err)
	}
}

func (s *server) revokeIntegration(hook bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		if err := s.Store.DeleteIntegration(r.Context(), id, hook); err != nil {
			s.handleError(w, r, err)
			return
		}
		action := "token.revoke"
		if hook {
			action = "webhook.delete"
		}
		s.logIntegration(r, action, id)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) issueToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string     `json:"name"`
		Scopes    []string   `json:"scopes"`
		CIDR      string     `json:"cidr"`
		ExpiresAt *time.Time `json:"expiresAt"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if !validIntegration(in.Name, in.Scopes, scopes) || in.ExpiresAt != nil && in.ExpiresAt.Unix() <= time.Now().Unix() {
		writeError(w, 400, "invalid_token", "choose a name, scopes and a future expiration if set")
		return
	}
	in.CIDR = strings.TrimSpace(in.CIDR)
	if in.CIDR != "" {
		p, err := netip.ParsePrefix(in.CIDR)
		if err != nil {
			addr, err := netip.ParseAddr(in.CIDR)
			if err != nil || addr.Zone() != "" {
				writeError(w, 400, "invalid_cidr", "invalid IP or subnet")
				return
			}
			addr = addr.Unmap()
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		if p.Addr().Is4In6() {
			writeError(w, 400, "invalid_cidr", "use an IPv4 subnet")
			return
		}
		in.CIDR = p.Masked().String()
	}
	out, err := s.Store.CreateAPIToken(r.Context(), store.APIToken{Name: in.Name, Scopes: in.Scopes, CIDR: in.CIDR, ExpiresAt: in.ExpiresAt})
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	s.logIntegration(r, "token.create", out.ID)
	writeJSON(w, 201, out)
}

func (s *server) issueWebhook(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string   `json:"name"`
		URL    string   `json:"url"`
		Events []string `json:"events"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	if !validIntegration(in.Name, in.Events, hookTypes) || !routing.ValidListURL(in.URL) {
		writeError(w, 400, "invalid_webhook", "expected a name, events and public HTTPS URL with no credentials, port, query or fragment")
		return
	}
	u, _ := url.Parse(in.URL)
	out, err := s.Store.CreateWebhook(r.Context(), store.Webhook{Name: in.Name, Host: u.Hostname(), Events: in.Events}, in.URL)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	s.logIntegration(r, "webhook.create", out.ID)
	writeJSON(w, 201, out)
}

// Token endpoints are an independent allowlist, not a bypass for requireAdmin.
// Never reuse the browser's userDTO: it contains subscription and Amnezia secrets.
func (s *server) tokenRoutes(r chi.Router) {
	r.Get("/users", s.permit("users:read", s.externalUsers))
	r.Get("/users/{id}", s.permit("users:read", s.externalUser))
	r.Get("/users/{id}/links", s.permit("users:links", s.userLinks))
	r.Post("/users", s.permit("users:write", s.externalCreate))
	r.Put("/users/{id}/enabled", s.permit("users:write", s.externalUser))
	r.Post("/users/{id}/extend", s.permit("users:write", s.externalUser))
	r.Post("/users/{id}/reset-traffic", s.permit("users:write", s.externalUser))
	r.Delete("/users/{id}", s.permit("users:delete", s.deleteUser))
}

func (s *server) permit(scope string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		now, ip := time.Now(), clientIP(r)
		if !s.tokenLimiter.allow(ip, now) {
			writeError(w, 429, "rate_limited", "too many API requests")
			return
		}
		auth := r.Header.Values("Authorization")
		if len(auth) != 1 || len(auth[0]) != len("Bearer mp_")+52 || !strings.HasPrefix(auth[0], "Bearer mp_") {
			writeError(w, 401, "unauthenticated", "bearer token required")
			return
		}
		token, err := s.Store.FindAPIToken(r.Context(), strings.TrimPrefix(auth[0], "Bearer "))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, 401, "unauthenticated", "invalid token")
			return
		}
		if err != nil {
			s.handleError(w, r, err)
			return
		}
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
			defer cancel()
			status := ww.Status()
			if status == 0 {
				status = 500
			}
			path := strings.TrimPrefix(chi.RouteContext(r.Context()).RoutePattern(), s.prefix)
			if err := s.Store.SaveTokenUse(ctx, store.TokenUse{TokenID: token.ID, At: now, IP: ip, Method: r.Method, Path: path, Status: status}); err != nil {
				s.Logger.Warn("token activity write failed", "err", err)
			}
		}()
		if token.ExpiresAt != nil && !now.Before(*token.ExpiresAt) {
			writeError(ww, 401, "unauthenticated", "invalid token")
			return
		}
		if token.CIDR != "" {
			prefix, pe := netip.ParsePrefix(token.CIDR)
			addr, ae := netip.ParseAddr(ip)
			if pe != nil || ae != nil || !prefix.Contains(addr.Unmap()) {
				writeError(ww, 403, "forbidden", "address not allowed")
				return
			}
		}
		if !slices.Contains(token.Scopes, scope) {
			writeError(ww, 403, "forbidden", "missing scope")
			return
		}
		next(ww, r)
	}
}

type externalUser struct {
	ID             int64          `json:"id"`
	Name           string         `json:"name"`
	Enabled        bool           `json:"enabled"`
	Status         service.Status `json:"status"`
	TrafficLimit   int64          `json:"trafficLimit"`
	TrafficUsed    int64          `json:"trafficUsed"`
	SpeedLimitMbps int            `json:"speedLimitMbps"`
	ExpireAt       *time.Time     `json:"expireAt"`
	GroupIDs       []int64        `json:"groupIds"`
}

func external(u store.User) externalUser {
	return externalUser{ID: u.ID, Name: u.Name, Enabled: u.Enabled, Status: service.StatusOf(u, time.Now()), TrafficLimit: u.TrafficLimit, TrafficUsed: u.TrafficUsed, SpeedLimitMbps: u.SpeedLimitMbps, ExpireAt: u.ExpireAt, GroupIDs: append([]int64{}, u.GroupIDs...)}
}

func (s *server) externalUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Users.List(r.Context())
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	out := make([]externalUser, len(users))
	for i, u := range users {
		out[i] = external(u)
	}
	writeJSON(w, 200, out)
}
func (s *server) externalCreate(w http.ResponseWriter, r *http.Request) {
	var in userInputDTO
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.AmneziaKey != "" {
		writeError(w, 400, "bad_request", "importing private keys is not supported")
		return
	}
	u, err := s.Users.Create(r.Context(), 0, in.toInput())
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, 201, external(u))
}

func (s *server) externalUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var u store.User
	var err error
	switch {
	case r.Method == "GET":
		u, err = s.Users.Get(ctx, id)
	case r.Method == "PUT":
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if !decodeJSON(w, r, &in) {
			return
		}
		if in.Enabled == nil {
			writeError(w, 400, "bad_request", "enabled is required")
			return
		}
		u, err = s.Users.SetEnabled(ctx, 0, id, *in.Enabled)
	case strings.HasSuffix(r.URL.Path, "/extend"):
		var in extendDTO
		if !decodeJSON(w, r, &in) {
			return
		}
		u, err = s.Users.Extend(ctx, 0, id, in.Days)
	case strings.HasSuffix(r.URL.Path, "/reset-traffic"):
		u, err = s.Users.ResetTraffic(ctx, 0, id)
	default:
		writeError(w, 404, "not_found", "no such endpoint")
		return
	}
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, 200, external(u))
}
