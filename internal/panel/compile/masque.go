package compile

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"

	"panel/internal/panel/routing"
	"panel/internal/panel/store"
)

func IsMasque(p string) bool { return p == "masque" || p == "masque-h2" }
func MasqueALPN(p string) string {
	if p == "masque-h2" {
		return "h2"
	}
	return "h3"
}
func MasquePassword(ib store.Inbound, u store.User) string {
	h := hmac.New(sha256.New, []byte(u.UUID))
	fmt.Fprintf(h, "panel/masque/%d/%d", ib.ID, u.ID)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}
func validateMasque(ib store.Inbound) error {
	t := ib.Settings.TLS
	if t == nil || t.SNI == "" {
		return fmt.Errorf("MASQUE %d: missing TLS settings", ib.ID)
	}
	if _, err := tls.X509KeyPair([]byte(t.CertPEM), []byte(t.KeyPEM)); err != nil {
		return fmt.Errorf("MASQUE %d: invalid TLS certificate or key", ib.ID)
	}
	return nil
}
func pemLines(s string) []string {
	return strings.Split(strings.TrimSpace(strings.ReplaceAll(s, "\r", "")), "\n")
}
func masqueStream(alpn string, tlsSettings, options map[string]any) map[string]any {
	tlsSettings["alpn"] = []string{alpn}
	return map[string]any{"network": "masque", "security": "tls", "tlsSettings": tlsSettings, "masqueSettings": options}
}
func masqueWARP(w *routing.WarpAccount, addrs []string) map[string]any {
	host, p, _ := net.SplitHostPort(w.Endpoint)
	port, _ := strconv.Atoi(p)
	return map[string]any{"tag": routing.WARP, "protocol": "masque", "settings": map[string]any{"address": host, "port": port},
		"streamSettings": masqueStream(w.Masque, map[string]any{"serverName": "consumer-masque.cloudflareclient.com"}, map[string]any{"warp": map[string]any{"privateKey": w.PrivateKey, "publicKey": w.PeerPublicKey, "address": addrs}})}
}
