package nodeagent

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"panel/internal/agent"
	"panel/internal/nodeproto"
)

type trafficBatch struct {
	ID      string
	Traffic []agent.TrafficDelta
}

// A rejoined server must never replay another registration's state.
func (a *Agent) statePath(kind string) string {
	identity, _ := json.Marshal(a.cfg)
	return filepath.Join(a.dataDir, fmt.Sprintf("node-%x-%s.bin", sha256.Sum256(identity), kind))
}

// Protect cached credentials and reject corrupt or swapped files.
func (a *Agent) stateCipher() (cipher.AEAD, error) {
	key := sha256.Sum256([]byte("panel/node-state/v1\x00" + a.cfg.Token))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (a *Agent) save(kind string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	box, err := a.stateCipher()
	if err != nil {
		return err
	}
	data = box.Seal(nil, nil, data, []byte(filepath.Base(a.statePath(kind))))
	f, err := os.CreateTemp(a.dataDir, ".node-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), a.statePath(kind))
}

func (a *Agent) load(kind string, target any) bool {
	data, err := os.ReadFile(a.statePath(kind))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err == nil {
		var box cipher.AEAD
		box, err = a.stateCipher()
		if err == nil {
			data, err = box.Open(nil, nil, data, []byte(filepath.Base(a.statePath(kind))))
		}
	}
	if err == nil {
		err = json.Unmarshal(data, target)
	}
	if err != nil {
		a.log.Warn("read node state", "kind", kind, "err", err)
		return false
	}
	return true
}

func (a *Agent) forget(kind string) {
	if err := os.Remove(a.statePath(kind)); err != nil && !errors.Is(err, os.ErrNotExist) {
		a.log.Warn("remove node state", "kind", kind, "err", err)
	}
}

// Refresh the offline startup window only when the panel confirms the hash.
func (a *Agent) remember(resp nodeproto.SyncResponse) {
	if resp.Hash == "" {
		return
	}
	if resp.Configs != nil {
		if a.applied != resp.Hash {
			a.forget("config")
			return
		}
		resp.Commands, resp.CommandID = nil, ""
		if err := a.save("config", resp); err != nil {
			a.forget("config")
			a.log.Warn("save node config", "err", err)
		}
	} else if a.applied == resp.Hash {
		p := a.statePath("config")
		if info, err := os.Stat(p); err == nil && time.Since(info.ModTime()) > time.Hour {
			now := time.Now()
			if err := os.Chtimes(p, now, now); err != nil {
				a.log.Warn("refresh node config", "err", err)
			}
		}
	}
}

func (a *Agent) offline(ctx context.Context) {
	info, err := os.Stat(a.statePath("config"))
	if err != nil || time.Since(info.ModTime()) > 24*time.Hour || time.Since(info.ModTime()) < 0 {
		return
	}
	var cached nodeproto.SyncResponse
	if !a.load("config", &cached) || cached.Hash == "" || cached.Configs == nil {
		return
	}
	for rel, sum := range cached.Files {
		if !safeRel(rel) || a.cachedFileSum(a.abs(rel)) != sum {
			return
		}
	}
	cached.Commands, cached.CommandID = nil, ""
	a.log.Warn("panel unreachable, starting with cached node config")
	a.handle(ctx, cached)
}
