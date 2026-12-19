package api

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"panel/internal/panel/backup"
	"panel/internal/panel/store"
)

func (s *server) canRestore() bool { return s.TLS && s.Panel.WebRestore && s.Panel.Restart != nil }

func (s *server) restoreStatus(w http.ResponseWriter, r *http.Request) {
	status, at := backup.WebStatus(s.Panel.DataDir)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": s.canRestore(), "status": status, "at": at, "totp": adminFrom(r.Context()).TOTPSecret != ""})
}

func (s *server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	s.receiveArchive(w, r, false)
}

func (s *server) migrate(w http.ResponseWriter, r *http.Request) {
	s.receiveArchive(w, r, true)
}

func (s *server) receiveArchive(w http.ResponseWriter, r *http.Request, migration bool) {
	if !s.canRestore() || r.TLS == nil || r.Header.Get("X-Panel-Restore") != "1" || r.Header.Get("Origin") != "https://"+r.Host {
		writeError(w, 403, "restore_unavailable", "HTTPS and service restart required")
		return
	}
	if migration && backup.SetupCode(s.Panel.DataDir) == "" {
		writeError(w, 403, "invalid_setup_code", "migration unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, backup.MaxWebBytes+(16<<10))
	mr, err := r.MultipartReader()
	invalid := func() { writeError(w, 400, "invalid_archive", "invalid restore request") }
	if err != nil {
		invalid()
		return
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "credentials" {
		invalid()
		return
	}
	raw, err := io.ReadAll(io.LimitReader(part, 8193))
	var in struct {
		Password, Code, ArchivePassword string
		OriginalAddress                 bool
		Confirmed                       bool
	}
	if err != nil || len(raw) > 8192 || json.Unmarshal(raw, &in) != nil || !in.Confirmed {
		invalid()
		return
	}
	if migration && !backup.CheckSetupCode(s.Panel.DataDir, in.Code) {
		writeError(w, 403, "invalid_setup_code", "migration unavailable or invalid code")
		return
	}
	if !s.restoring.CompareAndSwap(false, true) {
		writeError(w, 409, "busy", "restore already running")
		return
	}
	queued := false
	defer func() {
		if !queued {
			s.restoring.Store(false)
		}
	}()
	var admin store.Admin
	fresh := func() bool { ok, e := s.Auth.SetupRequired(r.Context()); return e == nil && ok }
	if migration {
		if !fresh() || !backup.CheckSetupCode(s.Panel.DataDir, in.Code) {
			writeError(w, 403, "invalid_setup_code", "migration unavailable or invalid code")
			return
		}
	} else {
		admin = adminFrom(r.Context())
		if err = s.Auth.ConfirmRestore(r.Context(), admin, in.Password, in.Code); err != nil {
			s.authError(w, r, err)
			return
		}
	}
	file, err := mr.NextPart()
	if err != nil || file.FormName() != "archive" {
		invalid()
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, backup.MaxWebBytes+1))
	if len(data) > backup.MaxWebBytes {
		writeError(w, 413, "archive_size", "archive too large")
		return
	}
	if err != nil || len(data) == 0 {
		invalid()
		return
	}
	if _, err = mr.NextPart(); err != io.EOF {
		invalid()
		return
	}
	if backup.IsEncrypted(data) {
		data, err = backup.Decrypt(data, in.ArchivePassword)
		if err != nil {
			writeError(w, 400, "archive_password", "cannot decrypt backup")
			return
		}
	}
	if migration {
		cfg, e := backup.QueueMigration(r.Context(), s.Panel.DataDir, data, in.Code, in.OriginalAddress, fresh)
		if errors.Is(e, backup.ErrAddress) {
			writeError(w, 400, "address_unavailable", "original address unavailable")
			return
		}
		if errors.Is(e, backup.ErrUnknownArchive) {
			invalid()
			return
		}
		if e != nil {
			s.handleError(w, r, e)
			return
		}
		queued = true
		_, port, _ := net.SplitHostPort(cfg.Listen)
		time.AfterFunc(500*time.Millisecond, s.Panel.Restart)
		writeJSON(w, http.StatusAccepted, map[string]string{"port": port, "basePath": cfg.BasePath})
		return
	}
	err = backup.QueueWeb(r.Context(), s.Panel.DataDir, data, admin, func() bool {
		current, ok := s.currentAdmin(r)
		return ok && current.ID == admin.ID && current.AuthVersion == admin.AuthVersion
	})
	if errors.Is(err, backup.ErrUnknownArchive) {
		writeError(w, 400, "unknown_archive", "unrecognized local backup")
		return
	}
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	queued = true
	time.AfterFunc(500*time.Millisecond, s.Panel.Restart)
	if err = s.Store.AddAudit(r.Context(), store.AuditEntry{AdminID: admin.ID, Action: "backup.restore_queued", TargetType: "system"}, time.Now()); err != nil {
		s.Logger.Warn("restore audit", "err", err)
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"restarting": true})
}
