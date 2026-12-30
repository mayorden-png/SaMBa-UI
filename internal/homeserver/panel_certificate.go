// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The private listener already validates and reloads the leaf on each handshake.
// Track only public metadata; never reopen the bundle from an HTTP handler.
type certificateInfo struct {
	Expires time.Time `json:"expires"`
	Renewal string    `json:"renewal"`
}

func (s *Server) SetPanelExpiry(expiry time.Time) {
	s.panelExpiry.Store(expiry.UTC().Unix())
}

func renewalState(pidfile, proc string) string {
	raw, err := os.ReadFile(pidfile)
	if err != nil {
		return "Статус не подтверждён"
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 31)
	if err != nil || pid == 0 {
		return "Некорректный PID службы"
	}
	command, err := os.ReadFile(filepath.Join(proc, strconv.FormatUint(pid, 10), "cmdline"))
	if err == nil && bytes.Contains(append([]byte{0}, command...), []byte("\x00/opt/etc/init.d/S99homeserver-smb-ui-renew\x00")) {
		return "Служба работает"
	}
	if os.IsNotExist(err) || err == nil {
		return "Процесс не найден"
	}
	return "Нет данных о процессе"
}

func (s *Server) currentCertificate() *certificateInfo {
	seconds := s.panelExpiry.Load()
	if seconds == 0 {
		return nil
	}
	return &certificateInfo{Expires: time.Unix(seconds, 0).UTC(), Renewal: renewalState("/tmp/homeserver-smb-renew.pid", "/proc")}
}
