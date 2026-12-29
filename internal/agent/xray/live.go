package xray

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"time"

	"panel/internal/shared/privatefile"
)

// HandlerService can change routing and listeners. Never expose it on TCP,
// even on loopback. Older binaries keep the original stats-only endpoint.
func (a *Adapter) privateAPI(ctx context.Context, cfg []byte) ([]byte, bool) {
	if runtime.GOOS != "linux" || !filepath.IsAbs(a.socket) || len(a.socket) >= 108 {
		return nil, false
	}
	var major, month, day int
	if n, _ := fmt.Sscanf(a.coreVersion(ctx), "%d.%d.%d", &major, &month, &day); n != 3 || major < 26 || major == 26 && (month < 11 || month == 11 && day < 9) {
		return nil, false
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(cfg, &root) != nil || root["inbounds"] == nil {
		return nil, false
	}
	var api struct {
		Listen   string
		Tag      string
		Services []string
	}
	if json.Unmarshal(root["api"], &api) != nil || api.Listen != a.apiAddr || api.Tag != "api" || !reflect.DeepEqual(api.Services, []string{"StatsService"}) {
		return nil, false
	}
	dir := filepath.Dir(a.socket)
	if os.MkdirAll(dir, 0700) != nil {
		return nil, false
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, false
	}
	root["api"], _ = json.Marshal(map[string]any{"listen": a.socket, "tag": "api", "services": []string{"StatsService", "HandlerService"}})
	b, err := json.MarshalIndent(root, "", "  ")
	return b, err == nil
}

// Xray leaves its Unix listener behind after an unclean exit.
func (a *Adapter) cleanSocket() error {
	info, err := os.Lstat(a.socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return nil
	}
	conn, err := net.DialTimeout("unix", a.socket, time.Second)
	if err == nil {
		conn.Close()
		return errors.New("Xray control socket already in use")
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return os.Remove(a.socket)
	}
	return err
}

type object = map[string]any
type clients map[string]object

// Extract only supported client lists. The remainder must match exactly,
// including routing, transports, listener order and unsupported protocols.
func splitClients(cfg []byte, socket string) (object, map[string]clients, bool) {
	var root object
	d := json.NewDecoder(bytes.NewReader(cfg))
	d.UseNumber()
	if d.Decode(&root) != nil {
		return nil, nil, false
	}
	api, _ := root["api"].(object)
	if api["listen"] != socket {
		return nil, nil, false
	}
	ins, _ := root["inbounds"].([]any)
	lists := map[string]clients{}
	for _, v := range ins {
		in, _ := v.(object)
		tag, _ := in["tag"].(string)
		if !strings.HasPrefix(tag, "in-") {
			continue
		}
		switch in["protocol"] {
		case "vless", "vmess", "trojan":
		default:
			continue
		}
		settings, _ := in["settings"].(object)
		users, ok := settings["clients"].([]any)
		if !ok || lists[tag] != nil {
			return nil, nil, false
		}
		list := clients{}
		for _, u := range users {
			c, _ := u.(object)
			email, _ := c["email"].(string)
			if !strings.HasPrefix(email, "u") || list[email] != nil {
				return nil, nil, false
			}
			list[email] = c
		}
		lists[tag] = list
		delete(settings, "clients")
	}
	return root, lists, true
}

func (a *Adapter) tryLive(ctx context.Context, old, next []byte) bool {
	before, prev, ok := splitClients(old, a.socket)
	if !ok {
		return false
	}
	after, want, ok := splitClients(next, a.socket)
	if !ok || !reflect.DeepEqual(before, after) {
		return false
	}
	// Xray can keep authenticated streams alive after rmu. Check every
	// listener before adding any users: if even one needs a revocation or
	// key rotation, restart immediately instead of waiting for live RPCs.
	for tag, list := range prev {
		for email, current := range list {
			if !reflect.DeepEqual(current, want[tag][email]) {
				return false
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ins, _ := after["inbounds"].([]any)
	for _, v := range ins {
		in, _ := v.(object)
		tag, _ := in["tag"].(string)
		if len(prev[tag]) == len(want[tag]) {
			continue
		}
		if !a.updateUsers(ctx, in, tag, prev[tag], want[tag]) {
			return false
		}
	}
	return true
}

func (a *Adapter) updateUsers(ctx context.Context, in object, tag string, old, want clients) bool {
	server := "--server=unix://" + a.socket
	var add []object
	for k, u := range want {
		if _, exists := old[k]; !exists {
			add = append(add, u)
		}
	}
	if len(add) > 0 {
		in["settings"].(object)["clients"] = add
		data, err := json.Marshal(object{"inbounds": []object{in}})
		if err != nil {
			return false
		}
		path := filepath.Join(filepath.Dir(a.socket), "add.json")
		defer os.Remove(path)
		if privatefile.Write(path, data) != nil {
			return false
		}
		if _, err := a.runner.Run(ctx, 3*time.Second, "api", "adu", server, path); err != nil {
			return false
		}
	}
	out, err := a.runner.Run(ctx, 3*time.Second, "api", "inbounduser", server, "-tag="+tag)
	return err == nil && matches(out, want)
}

func matches(raw []byte, want clients) bool {
	var result struct {
		Users []struct {
			Email   string
			Account object
		}
	}
	if json.Unmarshal(raw, &result) != nil || len(result.Users) != len(want) {
		return false
	}
	seen := map[string]bool{}
	for _, u := range result.Users {
		c := want[u.Email]
		if c == nil || seen[u.Email] {
			return false
		}
		seen[u.Email] = true
		for key, value := range c {
			if key != "email" && !reflect.DeepEqual(u.Account[key], value) {
				return false
			}
		}
	}
	return true
}
