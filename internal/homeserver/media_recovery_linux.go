// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

type mediaRecoveryEdit struct {
	Path             string
	Device, Inode    uint64
	UID              uint32
	OldGID, NewGID   int
	OldMode, NewMode fs.FileMode
}

type mediaRightsRecovery struct {
	OldConfig, NewConfig []byte
	OldGroup, NewGroup   []byte
	Edits                []mediaRecoveryEdit
}

func permissionBits(mode fs.FileMode) fs.FileMode {
	return mode & (fs.ModePerm | fs.ModeSetgid | fs.ModeSetuid | fs.ModeSticky)
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (m *Manager) saveMediaRecovery(record mediaRightsRecovery) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	dir := filepath.Join(m.data, "backups")
	f, err := os.CreateTemp(dir, ".media-rights-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := writeFile(f, raw); err != nil {
		return err
	}
	if err := os.Link(f.Name(), filepath.Join(dir, mediaRecoveryName)); err != nil {
		return fmt.Errorf("не удалось создать журнал изменения прав: %w", err)
	}
	return syncDirectory(dir)
}

func (m *Manager) clearMediaRecovery() error {
	dir := filepath.Join(m.data, "backups")
	if err := os.Remove(filepath.Join(dir, mediaRecoveryName)); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func (m *Manager) recoverMediaRights() error {
	path := filepath.Join(m.data, "backups", mediaRecoveryName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("журнал восстановления прав недоступен")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var record mediaRightsRecovery
	if err := json.Unmarshal(raw, &record); err != nil || len(record.OldConfig) == 0 || len(record.NewConfig) == 0 {
		return errors.New("журнал восстановления прав повреждён")
	}
	root, err := m.openMediaRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	return m.restoreMediaRecovery(root, record)
}

func (m *Manager) restoreMediaRecovery(root *os.Root, record mediaRightsRecovery) error {
	if err := restoreAccessState(root, record, m.conf, entwareGroupFile); err != nil {
		return err
	}
	if err := m.reload(); err != nil {
		return err
	}
	return m.clearMediaRecovery()
}

func restoreAccessState(root *os.Root, record mediaRightsRecovery, configPath, groupPath string) error {
	currentConfig, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	currentGroup, err := os.ReadFile(groupPath)
	if err != nil {
		return err
	}
	if (!bytes.Equal(currentConfig, record.OldConfig) && !bytes.Equal(currentConfig, record.NewConfig)) ||
		(!bytes.Equal(currentGroup, record.OldGroup) && !bytes.Equal(currentGroup, record.NewGroup)) {
		return errors.New("конфигурация или группы изменились вне панели. Журнал восстановления сохранён")
	}
	for i := len(record.Edits) - 1; i >= 0; i-- {
		edit := record.Edits[i]
		if err := restoreMediaEntry(root, edit); err != nil {
			return fmt.Errorf("не удалось восстановить права %s: %w", edit.Path, err)
		}
	}
	if !bytes.Equal(currentGroup, record.OldGroup) {
		if err := replaceIdentity(groupPath, currentGroup, record.OldGroup); err != nil {
			return err
		}
	}
	if !bytes.Equal(currentConfig, record.OldConfig) {
		if err := replaceIdentity(configPath, currentConfig, record.OldConfig); err != nil {
			return err
		}
	}
	return nil
}

func restoreMediaEntry(root *os.Root, edit mediaRecoveryEdit) error {
	path, err := relativeFilePath(edit.Path)
	if err != nil {
		return err
	}
	entry, err := fileInfo(root, path)
	if err != nil {
		return err
	}
	stat := entry.Sys().(*syscall.Stat_t)
	if stat.Ino != edit.Inode || uint64(stat.Dev) != edit.Device || stat.Uid != edit.UID {
		return errors.New("объект изменился")
	}
	mode := permissionBits(entry.Mode())
	gid := int(stat.Gid)
	if gid == edit.OldGID && mode == edit.OldMode {
		return nil
	}
	if (gid != edit.OldGID && gid != edit.NewGID) ||
		(mode != edit.NewMode && mode != edit.OldMode && mode != edit.OldMode&^fs.ModeSetgid && mode != edit.NewMode&^fs.ModeSetgid) {
		return errors.New("права объекта изменились вне панели")
	}
	return writeMediaGroup(root, mediaGroupEdit{path: path, info: entry}, edit.OldGID, edit.OldMode)
}
