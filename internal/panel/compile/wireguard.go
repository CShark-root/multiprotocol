package compile

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"panel/internal/panel/store"
)

// Only the panel retains the seed. A node receives its own private key and
// public peer keys. Client profiles remain stable when other users change.
func wgKey(ib store.Inbound, purpose string) (*ecdh.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(ib.Settings.WireGuardSeed)
	if err != nil || len(seed) != 32 {
		return nil, errors.New("invalid WireGuard seed")
	}
	mac := hmac.New(sha256.New, seed)
	fmt.Fprintf(mac, "panel/wireguard/v1/%d/%s", ib.ID, purpose)
	key := mac.Sum(nil)
	key[0] &= 248
	key[31] &= 127
	key[31] |= 64
	return ecdh.X25519().NewPrivateKey(key)
}

func wgPeer(ib store.Inbound, u store.User) (*ecdh.PrivateKey, []string, error) {
	if u.ID < 1 || u.ID > 0xfffffd || u.UUID == "" {
		return nil, nil, errors.New("invalid WireGuard peer identity")
	}
	key, err := wgKey(ib, fmt.Sprintf("peer/%d/%s", u.ID, u.UUID))
	if err != nil {
		return nil, nil, err
	}
	n := u.ID + 1
	return key, []string{
		fmt.Sprintf("10.%d.%d.%d/32", n>>16, (n>>8)&255, n&255),
		fmt.Sprintf("fd42:7767::%x:%x/128", n>>16, n&65535),
	}, nil
}

func wireGuardInbound(ib store.Inbound, users []store.User) (map[string]any, error) {
	server, err := wgKey(ib, "server")
	if err != nil {
		return nil, err
	}
	peers := make([]any, 0, len(users))
	for _, u := range users {
		key, ips, err := wgPeer(ib, u)
		if err != nil {
			return nil, err
		}
		peers = append(peers, map[string]any{"email": Email(u.ID), "publicKey": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), "allowedIPs": ips})
	}
	in := xrayInbound(ib, nil)
	in["protocol"] = "wireguard"
	in["settings"] = map[string]any{"secretKey": base64.StdEncoding.EncodeToString(server.Bytes()), "address": []string{"10.0.0.1", "fd42:7767::1"}, "mtu": 1280, "peers": peers}
	return in, nil
}

// WireGuardProfile renders a native client file, never a proxy share URI.
func WireGuardProfile(ib store.Inbound, u store.User, endpoint string) (string, error) {
	if !u.CanAccess(ib.ID) {
		return "", errors.New("WireGuard peer has no access to this inbound")
	}
	if ib.Protocol != "wireguard" || !ib.Enabled || endpoint == "" || strings.ContainsAny(endpoint, "\r\n\x00") {
		return "", errors.New("invalid WireGuard endpoint")
	}
	server, err := wgKey(ib, "server")
	if err != nil {
		return "", err
	}
	peer, ips, err := wgPeer(ib, u)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s
DNS = 1.1.1.1, 1.0.0.1
MTU = 1280

[Peer]
PublicKey = %s
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = %s
PersistentKeepalive = 25
`, base64.StdEncoding.EncodeToString(peer.Bytes()), strings.Join(ips, ", "), base64.StdEncoding.EncodeToString(server.PublicKey().Bytes()), endpoint), nil
}
