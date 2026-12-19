package warp

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"panel/internal/panel/routing"
)

// RegisterMasque enrolls a fresh device. Never PATCH the user's live WG device.
func RegisterMasque(ctx context.Context) (*routing.WarpAccount, error) {
	bootstrap, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	priv, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return nil, err
	}
	encode := base64.StdEncoding.EncodeToString
	var first regResponse
	body := map[string]any{
		"key": encode(bootstrap.PublicKey().Bytes()), "key_type": "curve25519", "tunnel_type": "wireguard",
		"type": "Android", "model": "PC", "locale": "en_US", "install_id": "", "fcm_token": "",
		"serial": rand.Text(), "os_version": "", "tos": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	if err := deviceCall(ctx, true, http.MethodPost, "/reg", "", body, &first); err != nil {
		return nil, err
	}
	if first.ID == "" || strings.ContainsAny(first.ID, "/?#.") || first.Token == "" {
		return nil, errors.New("Cloudflare: missing device credentials")
	}
	acc := &routing.WarpAccount{ID: first.ID, Token: first.Token, Masque: "h3", RegisteredAt: time.Now().UTC(), PrivateKey: encode(priv)}
	success := false
	defer func() {
		if !success {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = Delete(cleanup, acc)
		}
	}()
	var reg regResponse
	if err := deviceCall(ctx, true, http.MethodPatch, "/reg/"+first.ID, first.Token, map[string]any{"key": encode(pub), "key_type": "secp256r1", "tunnel_type": "masque", "warp_enabled": true}, &reg); err != nil {
		return nil, err
	}
	if reg.WarpEnabled != nil && !*reg.WarpEnabled {
		return nil, errors.New("Cloudflare: WARP disabled on the new device")
	}
	if reg.ID != "" && reg.ID != first.ID || len(reg.Config.Peers) == 0 {
		return nil, errors.New("Cloudflare: missing MASQUE peer")
	}
	p := reg.Config.Peers[0]
	var der []byte
	if block, _ := pem.Decode([]byte(p.PublicKey)); block != nil {
		der = block.Bytes
	} else {
		der, _ = base64.StdEncoding.DecodeString(strings.TrimSpace(p.PublicKey))
	}
	key, _ := x509.ParsePKIXPublicKey(der)
	peer, ok := key.(*ecdsa.PublicKey)
	if !ok || peer.Curve != elliptic.P256() {
		return nil, errors.New("Cloudflare: invalid MASQUE public key")
	}
	acc.PeerPublicKey = encode(der)
	host := p.Endpoint.V4
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return nil, errors.New("Cloudflare: invalid MASQUE endpoint")
	}
	acc.Endpoint = net.JoinHostPort(ip.String(), "443")
	v4, _ := netip.ParseAddr(reg.Config.Interface.Addresses.V4)
	if !v4.Is4() {
		return nil, errors.New("Cloudflare: missing MASQUE IPv4")
	}
	acc.Address4 = v4.String() + "/32"
	if v6, err := netip.ParseAddr(reg.Config.Interface.Addresses.V6); err == nil && v6.Is6() && v6.Zone() == "" {
		acc.Address6 = v6.String() + "/128"
	}
	acc.WarpPlus = isPlus(reg)
	success = true
	return acc, nil
}
