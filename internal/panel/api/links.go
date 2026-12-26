package api

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"panel/internal/panel/config"
	"panel/internal/panel/routing"
	"panel/internal/panel/service"
	"panel/internal/panel/stealth"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
)

type linkDTO struct {
	WireGuard string   `json:"wireguard,omitempty"`
	InboundID int64    `json:"inboundId"`
	Remark    string   `json:"remark"`
	Protocol  string   `json:"protocol"`
	Transport string   `json:"transport"`
	Apps      []string `json:"apps"`  // client app families that can use it
	URL       string   `json:"url"`   // "" when the protocol has no share-link format
	InSub     bool     `json:"inSub"` // part of the user's subscription
}

func (s *server) userLinks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	u, err := s.Users.Get(r.Context(), id)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	inbounds, err := s.Inbounds.List(r.Context())
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	inbounds, err = s.Store.WithNodeHosts(r.Context(), inbounds)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	links := []linkDTO{}
	preview := make([]subscription.Preview, 0, len(inbounds))
	status := service.StatusOf(u, time.Now())
	for _, ib := range inbounds {
		var link string
		enabled := ib.Enabled && !subscription.ExcludedByQuota(ib, u)
		if enabled {
			link = subscription.Link(ib, u, s.PublicHost)
		}
		if status == service.StatusActive || status == service.StatusThrottled {
			preview = append(preview, subscription.PreviewInbound(ib, u, s.PublicHost, link != ""))
		}
		if enabled {
			var profile string
			if ib.Protocol == "wireguard" {
				profile, err = subscription.WireGuardConfig(ib, u, s.PublicHost)
				if err != nil {
					s.handleError(w, r, err)
					return
				}
			}
			links = append(links, linkDTO{
				WireGuard: profile,
				InboundID: ib.ID, Remark: ib.Remark, Protocol: ib.Protocol, Transport: ib.Transport,
				Apps: service.ClientApps(ib.Protocol, ib.Transport), URL: link, InSub: u.InSubscription(ib.ID),
			})
		}
	}
	sub := s.SubBaseURL + u.SubToken
	writeJSON(w, http.StatusOK, map[string]any{
		"subscriptionUrl": sub,
		"singboxUrl":      sub + "?format=singbox",
		"clashUrl":        sub + "?format=clash",
		"xrayUrl":         sub + "?format=links",
		"overLan":         s.SubOverLAN, // plain HTTP, test VM only
		"links":           links,
		"preview":         preview,
		"status":          status,
	})
}

// rand.Text() tokens: 26 characters of base32.
var subTokenRe = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// SubscriptionDeps is what the public subscription endpoint needs. It is a
// separate handler from the panel API: knowing a subscription link must not
// reveal where the panel lives.
type SubscriptionDeps struct {
	SubPath    string
	Store      *store.Store
	PublicHost string
	Decoy      config.DecoyMode
}

// wantsMihomo — формат Mihomo (Clash) для ?format=clash и приложений на нём:
// FlClash, Clash Meta for Android, Clash Verge, ClashMi. Обычная подписка им
// не годится: из ссылок они собирают прокси без ML-KEM и без правил, и
// трафик молча идёт напрямую.
func wantsMihomo(r *http.Request) bool {
	if f := r.URL.Query().Get("format"); f != "" {
		return f == "clash" || f == "mihomo"
	}
	ua := strings.ToLower(r.UserAgent())
	// Hiddify пишет в User-Agent и «ClashMeta», но ему лучше формат sing-box.
	if strings.Contains(ua, "hiddify") || strings.Contains(ua, "sing-box") {
		return false
	}
	for _, s := range []string{"clash", "mihomo"} {
		if strings.Contains(ua, s) {
			return true
		}
	}
	return false
}

// wantsSingBox picks the sing-box JSON format for ?format=singbox and for
// the official sing-box apps (SFA/SFI/SFM/SFT user agents).
func wantsSingBox(r *http.Request) bool {
	if f := r.URL.Query().Get("format"); f != "" {
		return f == "singbox"
	}
	ua := strings.ToLower(r.UserAgent())
	for _, s := range []string{"sing-box", "sfa/", "sfi/", "sfm/", "sft/", "hiddify"} {
		if strings.Contains(ua, s) {
			return true
		}
	}
	return false
}

func NewSubscription(d SubscriptionDeps) http.Handler {
	prefix := "/" + d.SubPath + "/"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		token, matched := strings.CutPrefix(r.URL.Path, prefix)
		if !matched || r.Method != http.MethodGet || !subTokenRe.MatchString(token) {
			stealth.Decoy(w, d.Decoy)
			return
		}
		u, err := d.Store.GetUserBySubToken(r.Context(), token)
		if err != nil {
			// Unknown and failing tokens look the same as any other miss.
			stealth.Decoy(w, d.Decoy)
			return
		}
		status := service.StatusOf(u, time.Now())
		if status != service.StatusActive && status != service.StatusThrottled {
			stealth.Decoy(w, d.Decoy)
			return
		}
		all, err := d.Store.ListInbounds(r.Context())
		if err != nil {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		all, err = d.Store.WithNodeHosts(r.Context(), all)
		if err != nil {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		inbounds := all[:0]
		for _, ib := range all {
			if subscription.ExcludedByQuota(ib, u) {
				continue
			}
			if u.InSubscription(ib.ID) {
				inbounds = append(inbounds, ib)
			}
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		var body []byte
		contentType := "text/plain; charset=utf-8"
		mihomo := wantsMihomo(r)
		format := r.URL.Query().Get("format")
		if format == "masque" || format == "wireguard" {
			id, parseErr := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
			if parseErr == nil {
				for _, ib := range inbounds {
					if ib.ID == id {
						if format == "wireguard" {
							var profile string
							profile, err = subscription.WireGuardConfig(ib, u, d.PublicHost)
							body = []byte(profile)
						} else {
							body, err = subscription.MasqueConfig(ib, u, d.PublicHost)
						}
						break
					}
				}
			}
			if err != nil || len(body) == 0 {
				stealth.Decoy(w, d.Decoy)
				return
			}
			if format == "wireguard" {
				h.Set("Content-Disposition", "attachment; filename=wg"+strconv.FormatInt(id, 10)+".conf")
				contentType = "application/octet-stream"
			} else {
				contentType = "application/json; charset=utf-8"
			}
		} else if mihomo || wantsSingBox(r) {
			rs := routing.Defaults()
			if _, err := d.Store.GetSetting(r.Context(), "routing", &rs); err != nil {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			if mihomo {
				body, err = subscription.MihomoConfig(inbounds, u, d.PublicHost, rs.Client)
				contentType = "text/yaml; charset=utf-8"
			} else {
				body, err = subscription.SingBoxConfig(inbounds, u, d.PublicHost, rs.Client)
				contentType = "application/json; charset=utf-8"
			}
			if err == subscription.ErrNoCompatibleInbound {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			if err != nil {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
		} else {
			body = []byte(subscription.Body(subscription.Links(inbounds, u, d.PublicHost)))
		}
		ss := subscription.DefaultSettings()
		if _, err := d.Store.GetSetting(r.Context(), subscription.SettingsKey, &ss); err != nil {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		ss.Headers(h, u)
		h.Set("Content-Type", contentType)
		if _, err := w.Write(body); err == nil {
			d.Store.LogSubFetch(r.Context(), u.ID, r.UserAgent(), clientIP(r), time.Now())
		}
	})
}
