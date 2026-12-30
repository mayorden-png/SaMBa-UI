// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
)

const (
	trialFolder  = "PanelMediaTest"
	trialRenamed = "PanelMediaTestRenamed"
	trialProbe   = "probe.txt"
	trialContent = "HomeServer MEDIA folder trial\n"
)

type mediaTrial struct {
	m         *Manager
	base      []byte
	newline   string
	info      fs.FileInfo
	current   string
	published bool
}

func (s *Server) EnableMediaTrial(backupDir string) error {
	listener, _, err := net.SplitHostPort(s.host)
	if err != nil || listener != "127.0.0.1" || s.web == nil || !s.web.singleAdmin || s.writes {
		return errors.New("тест MEDIA требует отдельного HTTPS-пилота через SSH")
	}
	base, err := s.m.snapshot()
	if err != nil {
		return err
	}
	doc, err := parse(base)
	if err != nil {
		return err
	}
	if _, exists := doc.section(trialFolder); exists {
		return errors.New("тестовая публикация уже существует")
	}
	// Refuse indirect configuration before creating anything on MEDIA.
	for _, name := range []string{trialFolder, trialRenamed} {
		target := filepath.Join(s.m.root, name)
		if err := doc.checkOverlap("", target); err != nil {
			return err
		}
		if _, err := doc.mediaPaths(target, "", s.m.resolve); err != nil {
			return err
		}
	}
	s.m.data = backupDir
	s.trial = &mediaTrial{m: s.m, base: base, newline: doc.newline}
	return nil
}

func (t *mediaTrial) config(name string) []byte {
	cfg := append([]byte(nil), t.base...)
	if !bytes.HasSuffix(cfg, []byte("\n")) {
		cfg = append(cfg, t.newline...)
	}
	lines := []string{"[" + trialFolder + "]",
		"    path = " + filepath.Join(t.m.root, name),
		"    guest ok = no", "    read only = yes",
		"    valid users = admin", "    hosts allow = " + Networks, ""}
	return append(cfg, strings.Join(lines, t.newline)...)
}

func (t *mediaTrial) state() (map[string]any, error) {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	if t.current != "" {
		if err := t.checkFolder(); err != nil {
			return nil, err
		}
	}
	return map[string]any{"folder": t.current, "published": t.published}, nil
}

func (t *mediaTrial) expectConfig(expected []byte) error {
	raw, err := t.m.snapshot()
	if err != nil || !bytes.Equal(raw, expected) {
		return errors.New("smb.conf изменился вне испытания")
	}
	return nil
}

func (t *mediaTrial) checkFolder() error {
	if err := rejectMediaMounts(t.m.root, filepath.Join(t.m.root, t.current)); err != nil {
		return err
	}
	root, err := t.m.openMediaRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(t.current)
	if err != nil || !info.IsDir() || !os.SameFile(t.info, info) {
		return errors.New("тестовая папка была заменена")
	}
	dir, err := root.OpenRoot(t.current)
	if err != nil {
		return err
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return err
	}
	entries, err := handle.ReadDir(-1)
	handle.Close()
	if err != nil || len(entries) != 1 || entries[0].Name() != trialProbe || !entries[0].Type().IsRegular() {
		return errors.New("содержимое тестовой папки изменилось")
	}
	probe, err := dir.ReadFile(trialProbe)
	if err != nil || string(probe) != trialContent {
		return errors.New("изменился служебный файл теста")
	}
	return nil
}

func (t *mediaTrial) start() error {
	if t.current != "" {
		return errors.New("испытание уже начато")
	}
	if err := t.expectConfig(t.base); err != nil {
		return err
	}
	if !t.m.preview {
		if err := t.m.requireMediaMount(); err != nil {
			return err
		}
		if _, err := t.m.master(); err != nil {
			return err
		}
	}
	root, err := t.m.openMediaRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range []string{trialFolder, trialRenamed} {
		if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return errors.New("тестовое имя занято или недоступно")
		}
	}
	if err := root.Mkdir(trialFolder, 0755); err != nil {
		return err
	}
	probe := filepath.Join(trialFolder, trialProbe)
	prepared := false
	defer func() {
		if !prepared {
			_ = root.Remove(probe)
			_ = root.Remove(trialFolder)
		}
	}()
	info, err := root.Lstat(trialFolder)
	if err != nil {
		return err
	}
	file, err := root.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if err := writeFile(file, []byte(trialContent)); err != nil {
		return err
	}
	t.current, t.info = trialFolder, info
	prepared = true
	next := t.config(trialFolder)
	if err := t.m.commitPublicationLocked(t.base, next); err != nil {
		if t.expectConfig(next) == nil {
			t.published = true
		}
		return err
	}
	t.published = true
	return nil
}

func (t *mediaTrial) unpublish() error {
	if !t.published {
		return nil
	}
	current := t.config(t.current)
	if err := t.expectConfig(current); err != nil {
		return err
	}
	if err := t.m.commitPublicationLocked(current, t.base); err != nil {
		return err
	}
	t.published = false
	return nil
}

func (t *mediaTrial) lifecycle(action string) error {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	switch action {
	case "start":
		return t.start()
	case "unpublish":
		return t.unpublish()
	case "cleanup":
		if err := t.unpublish(); err != nil {
			return err
		}
		if t.current == "" {
			return t.expectConfig(t.base)
		}
		_, err := t.changeFolderLocked(folderChange{Action: "remove", Path: t.current, Confirm: t.current})
		return err
	default:
		return errors.New("неизвестное действие теста MEDIA")
	}
}

func (t *mediaTrial) changeFolderLocked(req folderChange) (string, error) {
	if req.Path != t.current || t.current == "" {
		return "", errors.New("разрешена только созданная пилотом папка MEDIA")
	}
	switch req.Action {
	case "rename":
		if req.Path != trialFolder || req.Name != trialRenamed || !t.published {
			return "", errors.New("разрешено только переименование опубликованной тестовой папки")
		}
	case "remove":
		if t.published {
			return "", errors.New("сначала снимите тестовую публикацию")
		}
	default:
		return "", errors.New("неизвестное действие с каталогом")
	}
	if err := t.checkFolder(); err != nil {
		return "", err
	}
	expected := t.base
	if t.published {
		expected = t.config(t.current)
	}
	if err := t.expectConfig(expected); err != nil {
		return "", err
	}
	if req.Action == "remove" {
		if req.Confirm != t.current {
			return "", errors.New("введите точное имя непустой папки")
		}
		root, err := t.m.openMediaRoot()
		if err != nil {
			return "", err
		}
		defer root.Close()
		probe := filepath.Join(t.current, trialProbe)
		if err := root.Remove(probe); err != nil {
			return "", err
		}
		if err := root.Remove(t.current); err != nil {
			// Remove only the known file. Leave any unexpected contents intact.
			if file, open := root.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644); open == nil {
				_ = writeFile(file, []byte(trialContent))
			}
			return "", err
		}
		t.current, t.info = "", nil
		return ".", nil
	}
	result, err := t.m.changeMediaFolderLocked(req)
	if err != nil {
		if t.expectConfig(t.config(trialRenamed)) == nil {
			// A failed reload can leave the validated rename on disk.
			t.current = trialRenamed
		}
		return "", err
	}
	t.current = result
	if err := t.expectConfig(t.config(result)); err != nil {
		return "", fmt.Errorf("сверка изменённого пути: %w", err)
	}
	return result, nil
}
