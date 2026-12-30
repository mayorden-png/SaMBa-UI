// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

const entwareGroupFile = "/opt/etc/group"

type mediaGroupEdit struct {
	path string
	info fs.FileInfo
	gid  int
	mode fs.FileMode
}

type mediaGroupUpdate struct {
	oldGroup, newGroup []byte
	assign             map[string]int
	rootGIDExclusive   bool
}

func planMediaGroups(old map[string]string, shares map[string]mediaWriteGroup, relocate map[string]bool) (mediaGroupUpdate, error) {
	return planMediaGroupsFrom(old, shares, relocate, "/opt/etc", "/etc")
}

func planMediaGroupsFrom(old map[string]string, shares map[string]mediaWriteGroup, relocate map[string]bool, entware, system string) (mediaGroupUpdate, error) {
	update := mediaGroupUpdate{assign: map[string]int{}, rootGIDExclusive: true}
	var err error
	groupPath, userPath := filepath.Join(entware, "group"), filepath.Join(entware, "passwd")
	update.oldGroup, err = os.ReadFile(groupPath)
	if err != nil {
		return update, errors.New("не удалось прочитать группы Entware")
	}
	localUsers, err := os.ReadFile(userPath)
	if err != nil {
		return update, errors.New("не удалось прочитать пользователей Entware")
	}
	validUsers := map[string]bool{}
	usedIDs := map[int]bool{}
	for _, path := range []string{filepath.Join(system, "passwd"), filepath.Join(system, "group"), groupPath, userPath} {
		raw, err := os.ReadFile(path)
		if err != nil {
			return update, errors.New("не удалось проверить занятые UID/GID")
		}
		for _, row := range strings.Split(string(raw), "\n") {
			fields := strings.Split(row, ":")
			if len(fields) != 4 && len(fields) != 7 {
				continue
			}
			id, _ := strconv.Atoi(fields[2])
			usedIDs[id] = true
			if len(fields) == 7 {
				groupID, _ := strconv.Atoi(fields[3])
				usedIDs[groupID] = true
				if groupID == 0 && id != 0 {
					update.rootGIDExclusive = false
				}
			} else if id == 0 && fields[3] != "" && fields[3] != "root" {
				update.rootGIDExclusive = false
			}
		}
	}
	for _, row := range strings.Split(string(localUsers), "\n") {
		fields := strings.Split(row, ":")
		if len(fields) == 7 {
			uid, _ := strconv.Atoi(fields[2])
			shell := filepath.Base(fields[6])
			validUsers[fields[0]] = uid >= 1000 && (shell == "false" || shell == "nologin")
		}
	}
	groups := map[string]int{}
	var out strings.Builder
	for _, row := range strings.SplitAfter(string(update.oldGroup), "\n") {
		fields := strings.Split(strings.TrimSuffix(row, "\n"), ":")
		if len(fields) == 4 && safeName.MatchString(fields[0]) {
			name := fields[0]
			_, existed := old[name]
			share, managed := shares[name]
			if existed || managed {
				id, err := strconv.Atoi(fields[2])
				if err != nil || id < 2400 || groups[name] != 0 || !existed {
					return update, fmt.Errorf("группа %s уже используется вне управления ресурсами SMB", name)
				}
				if !managed || relocate[name] {
					retired := fmt.Sprintf("hs_retired_%d", id)
					for _, existing := range strings.Split(string(update.oldGroup), "\n") {
						if strings.HasPrefix(existing, retired+":") {
							return update, fmt.Errorf("служебная группа %s уже существует", retired)
						}
					}
					fmt.Fprintf(&out, "%s:x:%d:\n", retired, id)
					continue
				}
				groups[name] = id
				if strings.Join(share.members, ",") != fields[3] {
					fields[3] = strings.Join(share.members, ",")
					row = strings.Join(fields, ":") + "\n"
				}
			}
		}
		out.WriteString(row)
	}
	names := make([]string, 0, len(shares))
	for name := range shares {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		share := shares[name]
		for _, member := range share.members {
			if !validUsers[member] {
				return update, fmt.Errorf("у пользователя %s нет отдельной записи Entware без оболочки", member)
			}
		}
		gid := groups[name]
		if gid == 0 {
			if old[name] != "" && !relocate[name] {
				return update, fmt.Errorf("группа записи %s отсутствует", name)
			}
			gid = 2400
			for gid < 60000 && usedIDs[gid] {
				gid++
			}
			if gid == 60000 {
				return update, errors.New("нет свободных GID для групп SMB")
			}
			usedIDs[gid] = true
			if out.Len() != 0 && !strings.HasSuffix(out.String(), "\n") {
				out.WriteByte('\n')
			}
			fmt.Fprintf(&out, "%s:x:%d:%s\n", name, gid, strings.Join(share.members, ","))
		}
		if old[name] != share.path {
			update.assign[share.path] = gid
		}
	}
	update.newGroup = []byte(out.String())
	return update, nil
}

func (m *Manager) applyMediaGroups(old, updated []byte) (func(bool) error, error) {
	oldGroups, err := explicitMediaGroups(old)
	if err != nil {
		return nil, err
	}
	_, desired, err := mediaGroupConfig(updated, m.root)
	if err != nil {
		return nil, err
	}
	relocate := map[string]bool{}
	for name, path := range oldGroups {
		if share, ok := desired[name]; ok && share.path != path {
			_, err := os.Lstat(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			relocate[name] = err == nil
		}
	}
	update, err := planMediaGroups(oldGroups, desired, relocate)
	if err != nil {
		return nil, err
	}
	if len(update.assign) == 0 && bytes.Equal(update.oldGroup, update.newGroup) {
		return func(bool) error { return nil }, nil
	}
	root, err := m.openMediaRoot()
	if err != nil {
		return nil, err
	}
	var pending *mediaRightsRecovery
	finish := func(keep bool) error {
		defer root.Close()
		if pending == nil {
			return nil
		}
		if keep {
			return m.clearMediaRecovery()
		}
		return m.restoreMediaRecovery(root, *pending)
	}
	var edits []mediaGroupEdit
	for path, gid := range update.assign {
		path, err := m.resolve(path)
		if err != nil || rejectMediaMounts(m.root, path) != nil {
			return nil, errors.Join(errors.New("не удалось безопасно проверить дерево ресурса SMB"), finish(false))
		}
		relative, err := filepath.Rel(m.root, path)
		if err != nil {
			return nil, errors.Join(err, finish(false))
		}
		err = fs.WalkDir(root.FS(), filepath.ToSlash(relative), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !entry.IsDir() && !entry.Type().IsRegular() {
				return errors.New("символическая ссылка или специальный файл требуют отдельной проверки")
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			st := info.Sys().(*syscall.Stat_t)
			mode := info.Mode().Perm()
			if int(st.Gid) == gid && (info.IsDir() && mode&0070 == 0070 && info.Mode()&os.ModeSetgid != 0 || !info.IsDir() && mode&0060 == 0060) {
				return nil
			}
			if !info.IsDir() && st.Nlink > 1 || info.Mode()&os.ModeSetuid != 0 || !info.IsDir() && info.Mode()&os.ModeSetgid != 0 {
				return errors.New("жёсткая ссылка или специальные права требуют отдельной проверки")
			}
			if int(st.Gid) != gid && !(st.Gid == 0 && update.rootGIDExclusive) && (mode>>3&7)&^(mode&7) != 0 {
				return errors.New("существующая локальная группа имеет отдельные права")
			}
			mode = info.Mode() | 0060
			if info.IsDir() {
				mode |= 0010 | os.ModeSetgid
			}
			edits = append(edits, mediaGroupEdit{path, info, gid, mode})
			return nil
		})
		if err != nil {
			return nil, errors.Join(fmt.Errorf("права ресурса %s: %w", filepath.Base(path), err), finish(false))
		}
	}
	record := mediaRightsRecovery{OldConfig: old, NewConfig: updated, OldGroup: update.oldGroup, NewGroup: update.newGroup}
	for _, edit := range edits {
		stat := edit.info.Sys().(*syscall.Stat_t)
		record.Edits = append(record.Edits, mediaRecoveryEdit{
			Path: edit.path, Device: uint64(stat.Dev), Inode: stat.Ino, UID: stat.Uid,
			OldGID: int(stat.Gid), NewGID: edit.gid, OldMode: permissionBits(edit.info.Mode()), NewMode: permissionBits(edit.mode),
		})
	}
	if err := m.saveMediaRecovery(record); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	pending = &record
	if !bytes.Equal(update.oldGroup, update.newGroup) {
		if err := replaceIdentity(entwareGroupFile, update.oldGroup, update.newGroup); err != nil {
			return nil, errors.Join(err, finish(false))
		}
	}
	for _, edit := range edits {
		if err := writeMediaGroup(root, edit, edit.gid, edit.mode); err != nil {
			return nil, errors.Join(err, finish(false))
		}
	}
	return finish, nil
}

func writeMediaGroup(root *os.Root, edit mediaGroupEdit, gid int, mode fs.FileMode) error {
	file, err := root.OpenFile(filepath.FromSlash(edit.path), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(edit.info, actual) {
		return errors.New("файл изменился во время переноса группы записи")
	}
	group := actual.Sys().(*syscall.Stat_t).Gid
	if int(group) != gid {
		if err := file.Chown(-1, gid); err != nil {
			return err
		}
	}
	if err := file.Chmod(mode); err != nil {
		return errors.Join(err, file.Chown(-1, int(group)), file.Chmod(actual.Mode()))
	}
	return file.Sync()
}
