package subscription

import (
	"fmt"
	"regexp"
	"strings"

	"panel/internal/panel/store"
)

var (
	xrayRelease  = regexp.MustCompile(`^v?[0-9]{2}\.[0-9]{1,2}\.[0-9]{1,2}$`)
	singBoxToken = regexp.MustCompile(`(?i)\bsing-box[/ ]v?([^\s;(),]+)`)
)

// An application version (Hiddify, SFA, etc.) is not its core version.
// Require exactly one explicit, unambiguous version, including the patch.
func ReportsSingBox144(ua string) bool {
	if len(ua) > 512 {
		return false
	}
	m := singBoxToken.FindAllStringSubmatch(ua, 2)
	return len(m) == 1 && m[0][1] == "1.14.4"
}

// SingBox144Plan applies only to the client version reproduced on our VM.
// See SagerNet/sing-box#4520. Unknown server versions are neither removed
// nor counted as a safe alternative. Never unhide a user's excluded inbound.
func SingBox144Plan(inbounds []store.Inbound, u store.User, host string, version func(int64) string) (map[int64]bool, string) {
	if version == nil {
		return nil, ""
	}
	affected := map[int64]bool{}
	servers := map[int64]string{}
	alternative := false
	for _, ib := range inbounds {
		if !ib.Enabled || !u.InSubscription(ib.ID) || ExcludedByQuota(ib, u) || !usable(ib) || len(singboxOutbounds(ib, u, host)) == 0 {
			continue
		}
		if ib.Protocol != "vless" && ib.Protocol != "trojan" {
			alternative = true
			continue
		}
		v, ok := servers[ib.NodeID]
		if !ok {
			v = version(ib.NodeID)
			servers[ib.NodeID] = v
		}
		if !xrayRelease.MatchString(v) {
			continue
		}
		var year, month, day int
		if n, _ := fmt.Sscanf(strings.TrimPrefix(v, "v"), "%d.%d.%d", &year, &month, &day); n != 3 || month < 1 || month > 12 || day < 1 || day > 31 {
			continue
		}
		if year*10000+month*100+day >= 260908 {
			affected[ib.ID] = true
		} else {
			alternative = true
		}
	}
	if len(affected) == 0 {
		return nil, ""
	}
	if !alternative {
		return affected, "kept"
	}
	return affected, "filtered"
}
