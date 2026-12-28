package subscription

import "panel/internal/panel/store"

// ExcludedByQuota is shared with the public handler. Hysteria cannot enforce
// the user's reduced speed, so it pauses when the quota is exhausted.
func ExcludedByQuota(ib store.Inbound, u store.User) bool {
	return ib.Protocol == "hysteria2" && u.QuotaExceeded() && u.QuotaAction == "throttle"
}

// Preview describes generator output without credentials or generated configs.
type Preview struct {
	InboundID     int64  `json:"inboundId"`
	Remark        string `json:"remark"`
	Protocol      string `json:"protocol"`
	Transport     string `json:"transport"`
	Reason        string `json:"reason,omitempty"`
	Links         bool   `json:"links"`
	SingBox       bool   `json:"singbox"`
	LegacyReality string `json:"legacyReality,omitempty"`
	Mihomo        bool   `json:"mihomo"`
}

func PreviewInbound(ib store.Inbound, u store.User, host string, hasLink bool) Preview {
	p := Preview{InboundID: ib.ID, Remark: ib.Remark, Protocol: ib.Protocol, Transport: ib.Transport}
	switch {
	case !ib.Enabled:
		p.Reason = "disabled"
	case !u.InSubscription(ib.ID):
		p.Reason = "hidden"
	case ExcludedByQuota(ib, u):
		p.Reason = "quota"
	case ib.Protocol == "wireguard":
		p.Reason = "separate"
	case !usable(ib):
		p.Reason = "invalid"
	default:
		p.Links = hasLink
		p.SingBox = len(singboxOutbounds(ib, u, host)) != 0
		p.Mihomo = mihomoProxy(ib, u, host) != nil
	}
	return p
}
