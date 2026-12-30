// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (m *Manager) checkNewAccountAccess(user string) error {
	raw, err := m.snapshot()
	if err != nil {
		return err
	}
	doc, err := parse(raw)
	if err != nil {
		return err
	}
	for _, line := range doc.lines {
		if line.key == "include" || line.key == "copy" || line.key == "config backend" {
			return errors.New("для регистрации пользователя требуется явная конфигурация ресурсов SMB")
		}
	}
	for _, share := range doc.shares() {
		if strings.EqualFold(share.Name, "homes") || len(share.Readers) == 0 {
			return errors.New("ресурс без явного списка пользователей требует отдельной проверки доступа")
		}
		for _, name := range share.Readers {
			if !safeName.MatchString(name) || strings.EqualFold(name, user) {
				return errors.New("сначала проверьте список допущенных пользователей существующих ресурсов")
			}
		}
	}
	if err := inspectSystemIdentity("/etc/passwd", user, nil); err != nil {
		return err
	}
	return nil
}

func inspectSystemIdentity(path, name string, used map[int]bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return errors.New("не удалось проверить локальные учётные записи")
	}
	return inspectIdentity(raw, name, used)
}

func inspectIdentity(raw []byte, name string, used map[int]bool) error {
	for _, row := range strings.Split(string(raw), "\n") {
		if row == "" {
			continue
		}
		fields := strings.Split(row, ":")
		if len(fields) < 3 {
			return errors.New("формат локальной базы учётных записей не распознан")
		}
		if strings.EqualFold(fields[0], name) {
			return errors.New("имя уже занято локальной учётной записью или группой")
		}
		if used != nil {
			id, err := strconv.Atoi(fields[2])
			if err != nil {
				return errors.New("идентификатор локальной учётной записи не распознан")
			}
			used[id] = true
			if len(fields) == 7 {
				gid, err := strconv.Atoi(fields[3])
				if err != nil {
					return errors.New("идентификатор локальной группы не распознан")
				}
				used[gid] = true
			}
		}
	}
	return nil
}

func provisionSMBIdentity(entware, system, user string) (func() error, error) {
	if !safeName.MatchString(user) || protectedSambaUser(user) {
		return nil, errors.New("недопустимое имя для локальной записи SMB")
	}
	passwd := filepath.Join(entware, "passwd")
	group := filepath.Join(entware, "group")
	passwdRaw, err := os.ReadFile(passwd)
	if err != nil {
		return nil, errors.New("не удалось прочитать список пользователей Entware")
	}
	groupRaw, err := os.ReadFile(group)
	if err != nil {
		return nil, errors.New("не удалось прочитать список групп Entware")
	}
	used := make(map[int]bool)
	for _, raw := range [][]byte{passwdRaw, groupRaw} {
		if err := inspectIdentity(raw, user, used); err != nil {
			return nil, err
		}
	}
	for _, file := range []string{"passwd", "group"} {
		if err := inspectSystemIdentity(filepath.Join(system, file), user, used); err != nil {
			return nil, err
		}
	}
	id := 2200
	for id < 60000 && used[id] {
		id++
	}
	if id == 60000 {
		return nil, errors.New("нет свободного локального UID/GID для SMB")
	}
	newGroup := appendIdentity(groupRaw, fmt.Sprintf("%s:x:%d:", user, id))
	newPasswd := appendIdentity(passwdRaw, fmt.Sprintf("%s:!:%d:%d:SMB account:/nonexistent:/bin/false", user, id, id))
	if err := replaceIdentity(group, groupRaw, newGroup); err != nil {
		return nil, err
	}
	if err := replaceIdentity(passwd, passwdRaw, newPasswd); err != nil {
		if rollbackErr := replaceIdentity(group, newGroup, groupRaw); rollbackErr != nil {
			return nil, errors.New("запись пользователя не создана. Проверьте откат локальной группы")
		}
		return nil, err
	}
	return func() error {
		if err := replaceIdentity(passwd, newPasswd, passwdRaw); err != nil {
			return err
		}
		return replaceIdentity(group, newGroup, groupRaw)
	}, nil
}

func appendIdentity(raw []byte, line string) []byte {
	next := bytes.Clone(raw)
	if len(next) != 0 && next[len(next)-1] != '\n' {
		next = append(next, '\n')
	}
	return append(next, line+"\n"...)
}

func replaceIdentity(path string, expected, contents []byte) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("локальная база учётных записей недоступна для безопасной записи")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".smb-identity-*")
	if err != nil {
		return errors.New("не удалось подготовить локальную учётную запись")
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := inheritSharePermissions(f, info, info.Mode().Perm()); err != nil {
		return errors.New("не удалось сохранить права локальной базы учётных записей")
	}
	if err := writeFile(f, contents); err != nil {
		return errors.New("не удалось записать локальную учётную запись")
	}
	latest, statErr := os.Lstat(path)
	current, readErr := os.ReadFile(path)
	if statErr != nil || readErr != nil || !os.SameFile(info, latest) || !bytes.Equal(current, expected) {
		return errors.New("локальная база учётных записей изменилась во время операции")
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return errors.New("не удалось применить локальную учётную запись")
	}
	return syncDirectory(filepath.Dir(path))
}
