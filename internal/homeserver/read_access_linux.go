// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func (m *Manager) readAccess(ctx context.Context, user string, conf map[string]string, result *readAccessResult) error {
	list, err := m.routerAccounts()
	if err != nil {
		return err
	}
	active := false
	for _, account := range list {
		active = active || account.Name == user && !account.Disabled
	}
	if !active {
		result.Filesystem = "Учётная запись SMB отключена или отсутствует"
		return nil
	}
	if conf["force user"] != "" || includesSMBUser(users(conf["admin users"]), user) {
		result.Filesystem = "Ресурс использует особый контекст пользователя Samba"
		return nil
	}
	uid, groups, err := readEntwareIdentity(user, "/opt/etc")
	if err != nil {
		return err
	}
	path, err := m.resolve(conf["path"])
	if err != nil {
		return err
	}
	if err := rejectMediaMounts(m.root, path); err != nil {
		return err
	}
	root, err := m.openMediaRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	rel, err := filepath.Rel(m.root, path)
	if err != nil {
		return err
	}
	return inspectReadTree(ctx, root, filepath.ToSlash(rel), uid, groups, result)
}

func readEntwareIdentity(user, directory string) (uint32, map[uint32]bool, error) {
	passwd, err := os.ReadFile(filepath.Join(directory, "passwd"))
	if err != nil {
		return 0, nil, err
	}
	groupsRaw, err := os.ReadFile(filepath.Join(directory, "group"))
	if err != nil {
		return 0, nil, err
	}
	for _, entry := range strings.Split(string(passwd), "\n") {
		fields := strings.Split(entry, ":")
		if len(fields) != 7 || fields[0] != user {
			continue
		}
		uid, uidErr := strconv.ParseUint(fields[2], 10, 32)
		gid, gidErr := strconv.ParseUint(fields[3], 10, 32)
		if uidErr != nil || gidErr != nil || uid == 0 {
			break
		}
		groups := map[uint32]bool{uint32(gid): true}
		for _, row := range strings.Split(string(groupsRaw), "\n") {
			parts := strings.Split(row, ":")
			if len(parts) == 4 && includesSMBUser(strings.Split(parts[3], ","), user) {
				if value, err := strconv.ParseUint(parts[2], 10, 32); err == nil {
					groups[uint32(value)] = true
				}
			}
		}
		return uint32(uid), groups, nil
	}
	return 0, nil, errors.New("отдельная запись Entware не найдена")
}

func inspectReadTree(ctx context.Context, root *os.Root, start string, uid uint32, groups map[uint32]bool, result *readAccessResult) error {
	stop := errors.New("проверка остановлена")
	result.Filesystem = "Права Unix позволяют чтение проверенных объектов"
	err := fs.WalkDir(root.FS(), start, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.Checked >= 1024 {
			result.Filesystem = "Проверена только часть папки"
			return stop
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			result.Filesystem = "В папке есть объекты с особыми условиями доступа"
			return stop
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		stat := info.Sys().(*syscall.Stat_t)
		result.Checked++
		if !posixCanRead(info.Mode(), stat.Uid, stat.Gid, uid, groups) {
			result.Filesystem = "Права Unix ограничивают чтение части папки"
			return stop
		}
		return nil
	})
	if errors.Is(err, stop) {
		return nil
	}
	return err
}
