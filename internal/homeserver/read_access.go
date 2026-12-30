// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"errors"
	"io/fs"
	"net/http"
	"strings"
)

type readAccessResult struct {
	Configured string `json:"configured"`
	Filesystem string `json:"filesystem"`
	Checked    int    `json:"checked"`
}

func includesSMBUser(list []string, name string) bool {
	for _, entry := range list {
		if strings.EqualFold(entry, name) {
			return true
		}
	}
	return false
}

func posixCanRead(mode fs.FileMode, uid, gid, userID uint32, groups map[uint32]bool) bool {
	mask := fs.FileMode(4)
	if mode.IsDir() {
		mask |= 1
	}
	switch {
	case userID == uid:
		mode >>= 6
	case groups[gid]:
		mode >>= 3
	}
	return mode&mask == mask
}

func (s *Server) checkReadAccess(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() || !s.isPanelAdmin(r) {
		http.Error(w, "проверка доступна администратору", http.StatusForbidden)
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	raw, err := s.m.snapshot()
	if err != nil {
		answer(w, nil, err)
		return
	}
	doc, err := parse(raw)
	if err != nil {
		answer(w, nil, err)
		return
	}
	name, user := r.URL.Query().Get("share"), r.URL.Query().Get("user")
	if !safeName.MatchString(user) {
		answer(w, nil, errors.New("недопустимый пользователь SMB"))
		return
	}
	for _, section := range doc.sections {
		if section.name != name {
			continue
		}
		conf := doc.settings(section)
		if conf["path"] == "" {
			break
		}
		result := readAccessResult{Configured: "В списке доступа", Filesystem: "Не проверено"}
		if !includesSMBUser(users(conf["valid users"]), user) || includesSMBUser(users(conf["invalid users"]), user) || conf["available"] == "no" {
			result.Configured = "Доступ не назначен или ресурс отключён"
		} else if includesSMBUser(users(conf["write list"]), user) {
			result.Configured = "В списке чтения и записи"
		}
		if s.m.preview {
			result.Filesystem = "Локальная копия без рабочего экземпляра Samba"
		} else if s.m.readAccess(r.Context(), user, conf, &result) != nil {
			result.Filesystem = "Не удалось оценить права файловой системы"
		}
		answer(w, result, nil)
		return
	}
	answer(w, nil, errors.New("ресурс не найден"))
}
