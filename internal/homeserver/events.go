// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Event struct {
	At                                time.Time
	Category, Level, Message, Details string
}
type eventStore struct {
	mu     sync.Mutex
	path   string
	rows   []Event
	failed bool
}

func (ev *eventStore) init(dir string) {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	ev.path = filepath.Join(dir, "events.json")
	if info, e := os.Lstat(ev.path); e == nil && info.Mode().IsRegular() && info.Size() <= 256<<10 && info.Mode().Perm()&0077 == 0 {
		if data, e := os.ReadFile(ev.path); e == nil {
			var rows []Event
			if json.Unmarshal(data, &rows) == nil && len(rows) <= 256 {
				ev.rows = rows
			}
		}
	}
}

// Callers pass only public labels and fixed diagnostics, never raw request
// bodies, headers, provider responses, command output or user-supplied paths.
func (s *Server) event(category, level, title, detail string) {
	ev := &s.product.events
	ev.mu.Lock()
	defer ev.mu.Unlock()
	ev.rows = append(ev.rows, Event{time.Now(), category, level, title, detail})
	if len(ev.rows) > 256 {
		ev.rows = append([]Event(nil), ev.rows[len(ev.rows)-256:]...)
	}
	for ev.path != "" {
		raw, e := json.Marshal(ev.rows)
		if e != nil {
			return
		}
		if len(raw) <= 256<<10 {
			if atomicPrivate(ev.path, raw) != nil {
				ev.failed = true
			}
			return
		}
		if len(ev.rows) < 2 {
			return
		}
		ev.rows = ev.rows[1:]
	}
}
func (s *Server) eventList(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() {
		http.Error(w, "Нужен администратор", 403)
		return
	}
	ev := &s.product.events
	ev.mu.Lock()
	rows := append([]Event{}, ev.rows...)
	failed := ev.failed
	ev.mu.Unlock()
	for l, h := 0, len(rows)-1; l < h; l, h = l+1, h-1 {
		rows[l], rows[h] = rows[h], rows[l]
	}
	var notice string
	if !s.m.preview {
		smb, status := smbEvents(filepath.Join(routerRun, "log"))
		rows = append(rows, smb...)
		notice = status
	}
	for i := range rows {
		rows[i].At = rows[i].At.Local()
		switch rows[i].Category {
		case "check", "download", "integrity", "signature", "compatibility", "install", "rollback":
			rows[i].Category = "update"
		case "management":
			rows[i].Category = "system"
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].At.After(rows[j].At) })
	answer(w, map[string]any{"items": rows, "storageError": failed, "notice": notice}, nil)
}
