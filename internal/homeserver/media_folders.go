// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

func validMediaPath(name string) bool {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\"\x00\r\n\t%#;") {
		return false
	}
	_, err := filepath.Localize(name)
	if err != nil {
		return false
	}
	if name == "." {
		return true
	}
	for _, part := range strings.Split(name, "/") {
		if strings.Trim(part, " .") != part {
			return false
		}
	}
	return true
}

func (m *Manager) openMediaRoot() (*os.Root, error) {
	info, err := os.Lstat(m.root)
	if err != nil || !info.IsDir() {
		return nil, errors.New("папка MEDIA недоступна")
	}
	parent, err := os.OpenRoot(filepath.Dir(m.root))
	if err != nil {
		return nil, errors.New("папка MEDIA недоступна")
	}
	defer parent.Close()
	root, err := parent.OpenRoot(filepath.Base(m.root))
	if err != nil {
		return nil, errors.New("папка MEDIA недоступна")
	}
	if actual, err := root.Stat("."); err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil, errors.New("путь MEDIA изменился")
	}
	return root, nil
}

type folderChange struct{ Action, Path, Name, Confirm string }

func (m *Manager) changeMediaFolder(req folderChange) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.preview {
		return "", errors.New("общие операции MEDIA доступны только на копии")
	}
	return m.changeMediaFolderLocked(req)
}

func (m *Manager) changeMediaFolderLocked(req folderChange) (string, error) {
	if !validMediaPath(req.Path) || req.Path == "." ||
		strings.EqualFold(strings.SplitN(req.Path, "/", 2)[0], "SambaTest") {
		return "", errors.New("недопустимый или защищённый каталог MEDIA")
	}
	root, err := m.openMediaRoot()
	if err != nil {
		return "", err
	}
	defer root.Close()
	relative := filepath.FromSlash(req.Path)
	source, err := m.resolve(filepath.Join(m.root, relative))
	if err != nil {
		return "", err
	}
	if err := rejectMediaMounts(m.root, source); err != nil {
		return "", err
	}
	child, err := root.OpenRoot(relative)
	if err != nil {
		return "", errors.New("каталог недоступен")
	}
	// Use a single directory descriptor when checking the contents. Release it
	// before rename or removal, as an open handle can block these on Windows.
	f, err := child.Open(".")
	if err != nil {
		child.Close()
		return "", errors.New("не удалось открыть каталог")
	}
	entries, err := f.ReadDir(1)
	f.Close()
	child.Close()
	if err != nil && err != io.EOF {
		return "", errors.New("не удалось прочитать каталог")
	}
	old, err := m.snapshot()
	if err != nil {
		return "", err
	}
	doc, err := parse(old)
	if err != nil {
		return "", err
	}
	switch req.Action {
	case "rename":
		if !validMediaPath(req.Name) || req.Name == "." || strings.Contains(req.Name, "/") ||
			strings.EqualFold(req.Name, "SambaTest") || len(req.Name) > 160 {
			return "", errors.New("недопустимое новое имя каталога")
		}
		targetRelative := filepath.Join(filepath.Dir(relative), req.Name)
		if _, err := root.Lstat(targetRelative); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("каталог с таким именем уже существует или недоступен")
		}
		target := filepath.Join(m.root, targetRelative)
		next, err := doc.mediaPaths(source, target, m.resolve)
		if err != nil {
			return "", err
		}
		if err := root.Rename(relative, targetRelative); err != nil {
			return "", errors.New("не удалось переименовать каталог")
		}
		if !bytes.Equal(old, next) {
			if err := m.commitPublicationLocked(old, next); err != nil {
				if current, check := m.snapshot(); check != nil || !bytes.Equal(old, current) {
					return "", fmt.Errorf("не удалось подтвердить откат smb.conf после переименования: %w", err)
				}
				if restore := root.Rename(targetRelative, relative); restore != nil {
					return "", fmt.Errorf("не удалось обновить smb.conf и вернуть каталог %s", req.Name)
				}
				return "", err
			}
		}
		return filepath.ToSlash(targetRelative), nil
	case "remove":
		if len(entries) != 0 && req.Confirm != path.Base(req.Path) {
			return "", errors.New("для удаления непустого каталога введите его точное имя")
		}
		if _, err := doc.mediaPaths(source, "", m.resolve); err != nil {
			return "", err
		}
		if len(entries) == 0 {
			// Remove fails if files arrive between the check and the operation.
			if err := root.Remove(relative); err != nil {
				return "", errors.New("каталог изменился или недоступен для удаления")
			}
			return path.Dir(req.Path), nil
		}
		if err := fs.WalkDir(root.FS(), req.Path, func(_ string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !e.IsDir() && !e.Type().IsRegular() {
				return errors.New("в каталоге есть символическая ссылка или специальный файл")
			}
			return nil
		}); err != nil {
			return "", err
		}
		if err := root.RemoveAll(relative); err != nil {
			return "", errors.New("удаление завершилось не полностью; проверьте содержимое каталога")
		}
		return path.Dir(req.Path), nil
	default:
		return "", errors.New("неизвестное действие с каталогом")
	}
}

// mediaPaths rewrites only absolute share paths inside the moved tree.
// For deletion any affected publication is a blocker.
func (d document) mediaPaths(source, target string, resolve func(string) (string, error)) ([]byte, error) {
	var out strings.Builder
	underRoot := map[string]bool{}
	for _, section := range d.sections {
		values := d.settings(section)
		if _, ok := values["copy"]; ok {
			return nil, errors.New("конфигурация содержит наследуемые пути Samba")
		}
	}
	for _, line := range d.lines {
		if line.key == "include" || line.key == "config backend" || strings.HasSuffix(strings.TrimSpace(line.raw), "\\") {
			return nil, errors.New("нельзя надёжно проверить зависимости каталогов Samba")
		}
		if line.key != "path" {
			out.WriteString(line.raw)
			continue
		}
		item := line.val
		if !filepath.IsAbs(item) || strings.ContainsAny(item, "\"\r\n\x00#;%") {
			return nil, errors.New("в smb.conf есть неоднозначный путь к каталогу")
		}
		relative, err := filepath.Rel(source, filepath.Clean(item))
		if err != nil || !filepath.IsLocal(relative) {
			out.WriteString(line.raw)
			continue
		}
		if target == "" {
			return nil, errors.New("сначала снимите публикации каталога и вложенных папок")
		}
		if !underRoot[item] {
			if _, err := resolve(item); err != nil {
				return nil, err
			}
			underRoot[item] = true
		}
		value := filepath.Join(target, relative)
		if strings.Contains(item, "/") {
			value = filepath.ToSlash(value)
		}
		afterEquals := strings.IndexByte(line.raw, '=') + 1
		start := afterEquals + strings.Index(line.raw[afterEquals:], item)
		out.WriteString(line.raw[:start])
		out.WriteString(value)
		out.WriteString(line.raw[start+len(item):])
	}
	return []byte(out.String()), nil
}

func rejectMediaMounts(root, source string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	mounts, err := mediaMountPaths()
	if err != nil {
		return err
	}
	for _, mount := range mounts {
		if inside(root, mount) && (mount == source || inside(source, mount) || inside(mount, source)) {
			return errors.New("каталог содержит точку монтирования")
		}
	}
	return nil
}

func mediaMountPaths() ([]string, error) {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, errors.New("не удалось проверить точки монтирования")
	}
	var mounts []string
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, row := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(row)
		if len(fields) > 4 {
			mounts = append(mounts, unescape.Replace(fields[4]))
		}
	}
	return mounts, nil
}

func (m *Manager) requireMediaMount() error {
	mounts, err := mediaMountPaths()
	if err != nil {
		return err
	}
	for _, mount := range mounts {
		if mount == m.root {
			return nil
		}
	}
	return errors.New("том MEDIA не смонтирован")
}
