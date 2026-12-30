// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// RestoreBackupAccess applies verified metadata to an offline copy. The copy
// must contain both identity files and the original media tree.
func RestoreBackupAccess(blob []byte, password, directory string) error {
	payload, err := openBackup(blob, password)
	if err != nil {
		return err
	}
	member, exists := payload.Files[backupAccessName]
	if !exists {
		return errors.New("в архиве нет снимка прав MEDIA")
	}
	access, err := parseAccessBackup(member.Data)
	if err != nil {
		return err
	}
	return restoreAccessCopy(access, directory)
}

func restoreAccessCopy(access backupAccess, directory string) error {
	dir, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil || !inside(temp, dir) || len(strings.TrimPrefix(dir, temp)) < 2 {
		return errors.New("для восстановления укажите отдельную копию во временном каталоге Linux")
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return errors.New("путь копии должен быть существующим каталогом без символических ссылок")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := rejectMediaMounts(dir, dir); err != nil {
		return err
	}
	mediaRoot, err := root.OpenRoot("MEDIA")
	if err != nil {
		return err
	}
	defer mediaRoot.Close()
	type identityEdit struct {
		path      string
		old, next []byte
	}
	var identities []identityEdit
	for _, source := range []struct {
		name string
		rows []string
	}{{"passwd", access.Passwd}, {"group", access.Groups}} {
		relative := filepath.Join("etc", source.name)
		info, err := fileInfo(root, relative)
		if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return errors.New("на копии нужны отдельные файлы etc/passwd и etc/group")
		}
		raw, err := root.ReadFile(relative)
		if err != nil {
			return err
		}
		merged, err := mergeAccessRows(raw, source.rows)
		if err != nil {
			return err
		}
		identities = append(identities, identityEdit{filepath.Join(dir, relative), raw, merged})
	}
	for _, entry := range access.Entries {
		info, err := fileInfo(mediaRoot, filepath.FromSlash(entry.Path))
		if err != nil || info.IsDir() != entry.Dir ||
			(!entry.Dir && info.Sys().(*syscall.Stat_t).Nlink != 1) {
			return fmt.Errorf("сначала восстановите объект MEDIA на копии: %s", entry.Path)
		}
	}
	for _, edit := range identities {
		if !bytes.Equal(edit.old, edit.next) {
			if err := replaceIdentity(edit.path, edit.old, edit.next); err != nil {
				return err
			}
		}
	}
	if len(access.Reserved) > 0 {
		if err := root.MkdirAll("panel/backups", 0700); err != nil {
			return err
		}
		for _, name := range access.Reserved {
			path := filepath.Join("panel", "backups", deletedSMBPrefix+name)
			file, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if errors.Is(err, fs.ErrExist) {
				if info, err := fileInfo(root, path); err == nil && info.Mode().IsRegular() {
					continue
				}
			}
			if err != nil {
				return err
			}
			if err := writeFile(file, []byte("restored from archive\n")); err != nil {
				return err
			}
		}
	}
	for _, entry := range access.Entries {
		file, err := mediaRoot.Open(filepath.FromSlash(entry.Path))
		if err != nil {
			return err
		}
		info, err := file.Stat()
		if err == nil && (info.IsDir() != entry.Dir || !entry.Dir && info.Sys().(*syscall.Stat_t).Nlink != 1) {
			err = fs.ErrInvalid
		}
		if err == nil {
			stat := info.Sys().(*syscall.Stat_t)
			if stat.Uid != entry.UID || stat.Gid != entry.GID {
				err = file.Chown(int(entry.UID), int(entry.GID))
			}
		}
		if err == nil {
			err = file.Chmod(entry.Mode)
		}
		_ = file.Close()
		if err != nil {
			return fmt.Errorf("права MEDIA/%s: %w", entry.Path, err)
		}
	}
	return nil
}

func mergeAccessRows(raw []byte, rows []string) ([]byte, error) {
	merged := bytes.Clone(raw)
	for _, row := range rows {
		wanted := strings.Split(row, ":")
		found := false
		for _, line := range strings.Split(string(merged), "\n") {
			existing := strings.Split(line, ":")
			if len(existing) != len(wanted) || existing[0] != wanted[0] && existing[2] != wanted[2] {
				continue
			}
			existing[1] = wanted[1] // Account password/lock fields belong to the receiving system.
			if strings.Join(existing, ":") != row {
				return nil, fmt.Errorf("конфликт имени, UID/GID или состава группы: %s", wanted[0])
			}
			found = true
		}
		if !found {
			merged = appendIdentity(merged, row)
		}
	}
	return merged, nil
}
