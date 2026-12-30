// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

type labAccount struct {
	Credential credential `json:"credential"`
	Disabled   bool       `json:"disabled"`
	Protected  bool       `json:"protected"`
}

func (m *Manager) openLabAccounts() error {
	if !m.preview {
		return errors.New("требуется лабораторная копия")
	}
	if err := os.MkdirAll(m.data, 0700); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(m.data); err != nil || real != m.data {
		return errors.New("недопустимый каталог лабораторных учётных записей")
	}
	path := filepath.Join(m.data, "lab-samba-users.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		m.labAccounts = map[string]labAccount{"admin": {Protected: true}, "media": {Protected: true}, "sambatest": {Protected: true}}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32768 {
		return errors.New("некорректный файл лабораторных учётных записей")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &m.labAccounts) != nil || m.labAccounts == nil || len(m.labAccounts) > 64 {
		return errors.New("некорректные данные лабораторных учётных записей")
	}
	for _, name := range []string{"admin", "media", "sambatest"} {
		if !m.labAccounts[name].Protected {
			return errors.New("нарушена защита исходной учётной записи")
		}
	}
	return nil
}

func (m *Manager) labAccountChange(action, user, target, password, confirm string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.preview || m.labAccounts == nil || !safeName.MatchString(user) || strings.EqualFold(user, "root") {
		return errors.New("недопустимая операция с лабораторной учётной записью")
	}
	next := maps.Clone(m.labAccounts)
	known := func(name string) bool {
		for current := range next {
			if strings.EqualFold(current, name) {
				return true
			}
		}
		return false
	}
	account, exists := next[user]
	if account.Protected || (action != "enroll" && !exists) {
		return errors.New("исходная учётная запись защищена либо пользователь отсутствует")
	}
	var before []byte
	switch action {
	case "enroll", "password":
		if action == "enroll" && (known(user) || len(next) >= 64) {
			return errors.New("имя уже занято либо достигнут предел учётных записей")
		}
		if len(password) < 12 || len(password) > 256 || password != confirm || strings.ContainsAny(password, "\r\n\x00") {
			return errors.New("пароли должны совпадать и содержать от 12 до 256 байт")
		}
		salt := make([]byte, 32)
		if _, err := rand.Read(salt); err != nil {
			return err
		}
		hash, err := derivePassword(password, salt)
		if err != nil {
			return err
		}
		account.Credential = credential{Salt: salt, Hash: hash}
		next[user] = account
	case "enable", "disable":
		account.Disabled = action == "disable"
		next[user] = account
	case "rename", "delete":
		if action == "rename" && (!safeName.MatchString(target) || known(target) || strings.EqualFold(target, "root")) {
			return errors.New("новое имя недопустимо или занято")
		}
		if action == "delete" {
			if !account.Disabled || confirm != user || target != "" || password != "" {
				return errors.New("отключите пользователя и подтвердите его точное имя")
			}
			target = ""
		}
		var err error
		before, err = m.snapshot()
		if err != nil {
			return err
		}
		if err := m.changePublicationLocked(func(doc document) ([]byte, error) {
			return doc.replaceLabUser(user, target)
		}); err != nil {
			return err
		}
		delete(next, user)
		if target != "" {
			next[target] = account
		}
	default:
		return errors.New("неизвестная операция")
	}
	if err := replaceCredentials(filepath.Join(m.data, "lab-samba-users.json"), next); err != nil {
		if before != nil {
			if restore := m.changePublicationLocked(func(document) ([]byte, error) { return before, nil }); restore != nil {
				return errors.New("не удалось сохранить список пользователей и откатить копию smb.conf")
			}
		}
		return errors.New("не удалось сохранить лабораторный список пользователей")
	}
	m.labAccounts = next
	return nil
}

func (d document) replaceLabUser(old, next string) ([]byte, error) {
	var out strings.Builder
	for _, line := range d.lines {
		if line.key == "include" || line.key == "config backend" || strings.HasSuffix(strings.TrimSpace(line.raw), "\\") {
			return nil, errors.New("нельзя надёжно проверить упоминания пользователя")
		}
		fields := users(line.val)
		matched := false
		for i, value := range fields {
			if strings.EqualFold(value, old) {
				fields[i], matched = next, true
			}
		}
		if !matched {
			out.WriteString(line.raw)
			continue
		}
		if next == "" {
			return nil, errors.New("сначала удалите права пользователя во всех ресурсах")
		}
		switch line.key {
		case "valid users", "invalid users", "read list", "write list", "admin users", "force user":
			if strings.ContainsAny(line.val, "#;") {
				return nil, errors.New("неоднозначное правило доступа")
			}
			fmt.Fprintf(&out, "    %s = %s%s", line.key, strings.Join(fields, " "), d.newline)
		default:
			return nil, errors.New("в копии найдена нестандартная ссылка на пользователя")
		}
	}
	return []byte(out.String()), nil
}
