// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func (m *Manager) backupAccess(ctx context.Context, config []byte) ([]byte, error) {
	users, err := m.users()
	if err != nil {
		return nil, err
	}
	root, err := m.openMediaRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	markers, err := os.ReadDir(filepath.Join(m.data, "backups"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var reserved []string
	for _, entry := range markers {
		if name, ok := strings.CutPrefix(entry.Name(), deletedSMBPrefix); ok && entry.Type().IsRegular() {
			reserved = append(reserved, name)
			users[name] = true
		}
	}
	return collectBackupAccess(ctx, root, m.root, "/opt/etc", config, users, reserved)
}

func collectBackupAccess(ctx context.Context, root *os.Root, mediaPath, identityDir string, config []byte, users map[string]bool, reserved []string) ([]byte, error) {
	doc, err := parse(config)
	if err != nil {
		return nil, err
	}
	passwd, err := os.ReadFile(filepath.Join(identityDir, "passwd"))
	if err != nil {
		return nil, err
	}
	groups, err := os.ReadFile(filepath.Join(identityDir, "group"))
	if err != nil {
		return nil, err
	}
	data := backupAccess{Version: 1, Reserved: reserved}
	selectedGroups := map[string]bool{}
	for _, row := range strings.Split(string(passwd), "\n") {
		fields := strings.Split(row, ":")
		if len(fields) != 7 || !users[fields[0]] {
			continue
		}
		fields[1] = "!"
		data.Passwd = append(data.Passwd, strings.Join(fields, ":"))
		selectedGroups[fields[3]] = true
	}
	seen := map[string]bool{}
	for _, share := range doc.shares() {
		if !inside(mediaPath, share.Path) {
			return nil, errors.New("путь опубликованной папки находится вне MEDIA")
		}
		if err := rejectMediaMounts(mediaPath, share.Path); err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(mediaPath, share.Path)
		if err != nil {
			return nil, err
		}
		err = fs.WalkDir(root.FS(), filepath.ToSlash(rel), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if seen[path] {
				return nil
			}
			seen[path] = true
			if _, err := relativeFilePath(path); err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return errors.New("для специального объекта на MEDIA требуется отдельная копия прав")
			}
			if len(data.Entries) >= 100000 {
				return errors.New("слишком много объектов MEDIA для архива панели")
			}
			stat := info.Sys().(*syscall.Stat_t)
			data.Entries = append(data.Entries, backupAccessEntry{path, stat.Uid, stat.Gid, permissionBits(info.Mode()), info.IsDir()})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, row := range strings.Split(string(groups), "\n") {
		fields := strings.Split(row, ":")
		if len(fields) != 4 {
			continue
		}
		include := selectedGroups[fields[2]] || strings.HasPrefix(fields[0], "hs_")
		for _, member := range strings.Split(fields[3], ",") {
			include = include || users[member]
		}
		if include {
			fields[1] = "x"
			data.Groups = append(data.Groups, strings.Join(fields, ":"))
		}
	}
	raw, err := json.Marshal(data)
	if err == nil {
		_, err = parseAccessBackup(raw)
	}
	return raw, err
}
