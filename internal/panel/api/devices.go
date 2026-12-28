package api

import (
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"panel/internal/panel/service"
	"panel/internal/panel/store"
	"panel/internal/panel/validate"
)

var (
	hwidPattern     = regexp.MustCompile("^[a-zA-Z0-9=-]{10,64}$")
	clientPattern   = regexp.MustCompile(`(?i)\b(happ|v2raytun|v2rayng|hiddify|streisand|nekoray|nekobox|v2rayn|sfa|sfi|sfm|sft|clashmeta|mihomo|sing-box|xray)\b(?:[/ ]v?([0-9]+(?:\.[0-9]+){0,3}))?`)
	corePattern     = regexp.MustCompile(`(?i)\b(sing-box|xray|mihomo)[/ ]v?([0-9]+\.[0-9]+(?:\.[0-9]+){0,2})\b`)
	osPattern       = regexp.MustCompile(`(?i)\b(android|ios|windows|macos|linux|iphone|ipad|mac os x)\b`)
	metadataPattern = regexp.MustCompile(`^[\pL\pN ._()+,-]{1,48}$`)
)

func clientInfo(r *http.Request, u store.User) (store.DeviceInfo, string, string) {
	var info store.DeviceInfo
	// Clients sometimes echo identifiers in other headers. Clean them before
	// parsing device labels or recording the raw agent in subscription history.
	ids := r.Header.Values("X-Hwid")
	if len(ids) > 1 {
		return info, "", ""
	}
	hwid := r.Header.Get("X-Hwid")
	if len(hwid) > 128 {
		return info, "", ""
	}
	var patterns []string
	for _, v := range []string{u.SubToken, u.UUID, hwid} {
		if v != "" {
			patterns = append(patterns, regexp.QuoteMeta(v))
		}
	}
	var private *regexp.Regexp
	if len(patterns) > 0 {
		var err error
		private, err = regexp.Compile("(?i)" + strings.Join(patterns, "|"))
		if err != nil {
			return info, "", ""
		}
	}
	ua := r.UserAgent()
	if len(ua) > 512 {
		ua = ""
	} else if private != nil {
		ua = private.ReplaceAllLiteralString(ua, "[redacted]")
	}
	if m := clientPattern.FindStringSubmatch(ua); m != nil {
		info.App = strings.TrimSpace(m[1] + " " + m[2])
	}
	if m := corePattern.FindStringSubmatch(ua); m != nil {
		info.Core = m[1] + " " + m[2]
	}
	if !hwidPattern.MatchString(hwid) {
		hwid = ""
	}
	field := func(key string) string {
		v := strings.TrimSpace(r.Header.Get(key))
		if !metadataPattern.MatchString(v) || (private != nil && private.MatchString(v)) {
			return ""
		}
		return v
	}
	info.Model = field("X-Device-Model")
	info.OS = field("X-Device-OS")
	if info.OS == "" {
		info.OS = osPattern.FindString(ua)
		switch strings.ToLower(info.OS) {
		case "iphone", "ipad":
			info.OS = "iOS"
		case "mac os x":
			info.OS = "macOS"
		}
	}
	if info.OS != "" {
		info.OS = strings.TrimSpace(info.OS + " " + field("X-Ver-OS"))
	}
	return info, hwid, ua
}

func (d SubscriptionDeps) recordFetch(r *http.Request, u store.User, compatibility string) {
	info, hwid, ua := clientInfo(r, u)
	info.Compatibility = compatibility
	alert, err := d.Store.LogSubFetch(r.Context(), u.ID, ua, clientIP(r), hwid, info, time.Now())
	if err != nil {
		slog.Warn("subscription history write failed", "user", u.ID)
		return
	}
	if alert == nil {
		return
	}
	label := []string{}
	for _, v := range []string{info.Model, info.OS, info.App} {
		if v != "" {
			label = append(label, v)
		}
	}
	if len(label) == 0 {
		label = append(label, "HWID")
	}
	over := alert.Limit > 0 && alert.Count > alert.Limit
	severity := "info"
	if over {
		severity = "warning"
	}
	d.Events.Add(r.Context(), service.EventUserDevice, severity, u.ID, "", map[string]any{"name": u.Name, "device": strings.Join(label, " · "), "count": alert.Count, "limit": alert.Limit, "over": over})
}

func (s *server) userDevices(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := s.Store.Devices(r.Context(), id, time.Now())
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) updateDevices(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Limit   *int  `json:"limit"`
		ID      int64 `json:"id"`
		Trusted *bool `json:"trusted"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	var err error
	switch {
	case in.Limit != nil && *in.Limit >= 0 && *in.Limit <= 64 && in.ID == 0 && in.Trusted == nil:
		if _, err = s.Store.GetUser(r.Context(), id); err == nil {
			err = s.Store.SetDeviceLimit(r.Context(), id, *in.Limit)
		}
	case in.Limit == nil && in.ID > 0 && in.Trusted != nil:
		err = s.Store.TrustDevice(r.Context(), id, in.ID, *in.Trusted)
	default:
		err = validate.Fail("devices", "expected a limit from 0 to 64 or a device ID and trust status")
	}
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	s.userDevices(w, r)
}
