// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const uploadLimit = 1 << 30
const transferTimeout = 15 * time.Minute

// Search and sort before pagination. Keep directory navigation at the top.
func filterAndSortEntries(files []fileEntry, filter, field string, reverse bool) []fileEntry {
	if filter != "" {
		needle := strings.ToLower(filter)
		keep := files[:0]
		for _, f := range files {
			if strings.Contains(strings.ToLower(f.Name), needle) {
				keep = append(keep, f)
			}
		}
		files = keep
	}
	extension := func(name string) string { return strings.ToLower(filepath.Ext(name)) }
	sort.SliceStable(files, func(i, j int) bool {
		a, b := files[i], files[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		if reverse {
			a, b = b, a
		}
		order := 0
		switch field {
		case "size":
			order = cmp.Compare(a.Size, b.Size)
		case "type":
			order = cmp.Compare(extension(a.Name), extension(b.Name))
		case "modified":
			order = a.When.Compare(b.When)
		}
		if order == 0 {
			order = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		}
		return order < 0
	})
	return files
}

type fileEntry struct {
	Name string    `json:"name"`
	Dir  bool      `json:"dir"`
	Size int64     `json:"size"`
	When time.Time `json:"modified"`
}

func (s *Server) fileShare(w http.ResponseWriter, r *http.Request, name string) (*os.Root, error) {
	if s.web == nil || !s.web.singleAdmin || !s.writes || s.web.sessionUser(r) == "" {
		http.Error(w, "файлы доступны администратору", http.StatusForbidden)
		return nil, nil
	}
	if r.Method == http.MethodPost {
		if err := s.m.checkRightsReady(); err != nil {
			return nil, err
		}
	}
	raw, err := s.m.snapshot()
	if err != nil {
		return nil, err
	}
	doc, err := parse(raw)
	if err != nil {
		return nil, err
	}
	shares := doc.shares()
	for _, share := range shares {
		if share.Name != name || share.Disabled || share.Name == "SambaTest" {
			continue
		}
		dir, err := s.m.resolve(share.Path)
		if err != nil || dir == s.m.root {
			return nil, errors.New("каталог ресурса недоступен")
		}
		if err := rejectMediaMounts(s.m.root, dir); err != nil {
			return nil, err
		}
		for _, other := range shares {
			path := filepath.Clean(other.Path)
			if real, err := filepath.EvalSymlinks(path); err == nil {
				path = real
			}
			if other.Name != name && (path == dir || inside(path, dir) || inside(dir, path)) {
				return nil, errors.New("ресурс пересекается с другой публикацией")
			}
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return nil, errors.New("каталог ресурса недоступен")
		}
		root, err := s.m.openMediaRoot()
		if err != nil {
			return nil, err
		}
		defer root.Close()
		relative, err := filepath.Rel(s.m.root, dir)
		if err != nil {
			return nil, err
		}
		folder, err := root.OpenRoot(relative)
		if err != nil {
			return nil, err
		}
		if actual, err := folder.Stat("."); err != nil || !os.SameFile(info, actual) {
			folder.Close()
			return nil, errors.New("каталог ресурса изменился")
		}
		return folder, nil
	}
	return nil, errors.New("опубликованный ресурс не найден")
}

// Every operation is rooted at the selected share. Reject symlinks, special
// files and ambiguous paths even when they point somewhere within that share.
func relativeFilePath(value string) (string, error) {
	if value == "" {
		return ".", nil
	}
	if !fs.ValidPath(value) || value == "." || len(value) > 1024 || strings.ContainsAny(value, "\\:\r\n\x00") {
		return "", errors.New("укажите путь внутри ресурса")
	}
	for _, part := range strings.Split(value, "/") {
		if part != strings.TrimRight(part, " .") || strings.HasPrefix(strings.ToLower(part), ".homeserver-upload-") {
			return "", errors.New("служебный путь")
		}
	}
	return filepath.Localize(value)
}

func fileInfo(root *os.Root, path string) (fs.FileInfo, error) {
	for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil || !info.IsDir() {
			return nil, errors.New("родительский каталог недоступен")
		}
	}
	info, err := root.Lstat(path)
	if err == nil && !info.IsDir() && !info.Mode().IsRegular() {
		return nil, errors.New("символические ссылки и специальные файлы недоступны")
	}
	return info, err
}

func fileOnRequest(root *os.Root, value string) (string, fs.FileInfo, error) {
	path, err := relativeFilePath(value)
	if err != nil {
		return "", nil, err
	}
	info, err := fileInfo(root, path)
	return path, info, err
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	s.m.mu.Lock()
	root, err := s.fileShare(w, r, query.Get("share"))
	s.m.mu.Unlock()
	if err != nil || root == nil {
		if err != nil {
			answer(w, nil, err)
		}
		return
	}
	defer root.Close()
	name, info, err := fileOnRequest(root, query.Get("path"))
	if err != nil || !info.IsDir() {
		answer(w, nil, errors.New("каталог недоступен"))
		return
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(name))
	if err != nil {
		answer(w, nil, errors.New("не удалось прочитать каталог"))
		return
	}
	var files []fileEntry
	for _, entry := range entries {
		if _, err := relativeFilePath(entry.Name()); err != nil {
			continue
		}
		if info, err := entry.Info(); err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			files = append(files, fileEntry{info.Name(), info.IsDir(), info.Size(), info.ModTime()})
		}
	}
	files = filterAndSortEntries(files, query.Get("filter"), query.Get("sort"), query.Get("reverse") == "1")
	offset, _ := strconv.Atoi(query.Get("offset"))
	offset = min(max(offset, 0), len(files))
	end := min(offset+200, len(files))
	answer(w, map[string]any{"files": files[offset:end], "total": len(files), "offset": offset}, nil)
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	s.m.mu.Lock()
	root, err := s.fileShare(w, r, query.Get("share"))
	s.m.mu.Unlock()
	if err != nil || root == nil {
		if err != nil {
			answer(w, nil, err)
		}
		return
	}
	defer root.Close()
	name, info, err := fileOnRequest(root, query.Get("path"))
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	file, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		http.NotFound(w, r)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(transferTimeout))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
	w.Header().Set("ETag", fileVersion(info))
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func fileVersion(info fs.FileInfo) string {
	return fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size())
}

func (s *Server) changeFiles(w http.ResponseWriter, r *http.Request) {
	var req struct{ Share, Action, Path, Target, Confirm string }
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	s.fileWrites.Lock()
	defer s.fileWrites.Unlock()
	s.m.mu.Lock()
	root, err := s.fileShare(w, r, req.Share)
	s.m.mu.Unlock()
	if err != nil || root == nil {
		if err != nil {
			answer(w, nil, err)
		}
		return
	}
	defer root.Close()
	err = mutateShare(r.Context(), root, req.Action, req.Path, req.Target, req.Confirm)
	if err == nil {
		s.actionEvent("Файлы · %s · %s · %s", req.Share, req.Action, req.Path+req.Target)
	}
	answer(w, map[string]bool{"ok": err == nil}, err)
}

func mutateShare(ctx context.Context, root *os.Root, action, source, target, confirm string) error {
	dst, err := relativeFilePath(target)
	if err != nil {
		return err
	}
	if action != "delete" {
		if dst == "." {
			return errors.New("укажите имя назначения")
		}
		if _, err := fileInfo(root, dst); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("назначение уже существует или недоступно")
		}
	}
	if action == "mkdir" {
		return makeShareDirectory(root, dst)
	}
	src, info, err := fileOnRequest(root, source)
	if err != nil || src == "." {
		return errors.New("укажите существующий файл или папку внутри ресурса")
	}
	if action == "delete" {
		if confirm != info.Name() {
			return errors.New("введите точное имя удаляемого объекта")
		}
		return root.RemoveAll(src)
	}
	if src == dst || strings.HasPrefix(dst, src+string(filepath.Separator)) {
		return errors.New("назначение находится внутри исходной папки")
	}
	switch action {
	case "copy":
		return stageShareCopy(ctx, root, src, dst, info)
	case "move":
		return renameShareNoReplace(root, src, dst)
	default:
		return errors.New("неизвестное действие")
	}
}

func stageShareCopy(ctx context.Context, root *os.Root, src, dst string, info fs.FileInfo) error {
	return stageCopyBetween(ctx, root, root, src, dst, info)
}

func stageCopyBetween(ctx context.Context, source, target *os.Root, src, dst string, info fs.FileInfo) error {
	stage, err := shareStage(target, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer target.RemoveAll(stage)
	staged := filepath.Join(stage, "copy")
	parent, err := fileInfo(target, filepath.Dir(dst))
	if err != nil {
		return err
	}
	if err := copyShareFile(ctx, source, target, src, staged, info, parent); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return renameShareNoReplace(target, staged, dst)
}

func shareStage(root *os.Root, parent string) (string, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	stage := filepath.Join(parent, ".homeserver-upload-"+hex.EncodeToString(token[:]))
	if err := root.Mkdir(stage, 0700); err != nil {
		return "", err
	}
	return stage, nil
}

func copyShareFile(ctx context.Context, source, target *os.Root, src, dst string, info, parent fs.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if info.IsDir() {
		if err := makeShareDirectoryWithParent(target, dst, parent); err != nil {
			return err
		}
		destination, err := target.Stat(dst)
		if err != nil {
			return err
		}
		entries, err := fs.ReadDir(source.FS(), filepath.ToSlash(src))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			from, to := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
			if _, err := relativeFilePath(filepath.ToSlash(from)); err != nil {
				return err
			}
			child, err := fileInfo(source, from)
			if err != nil {
				return err
			}
			if err := copyShareFile(ctx, source, target, from, to, child, destination); err != nil {
				return err
			}
		}
		return visitTransferFiles(source, target, src, dst, info, copySMBStreams)
	}
	input, err := source.Open(src)
	if err != nil {
		return err
	}
	defer input.Close()
	if opened, err := input.Stat(); err != nil || !os.SameFile(opened, info) {
		return errors.New("исходный файл изменился")
	}
	output, err := target.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := inheritSharePermissions(output, parent, parent.Mode().Perm()&0666); err != nil {
		_ = output.Close()
		_ = target.Remove(dst)
		return err
	}
	_, err = io.Copy(output, input)
	if err == nil {
		err = copySMBStreams(input, output)
	}
	if err == nil {
		err = output.Sync()
	}
	if err := errors.Join(err, output.Close()); err != nil {
		_ = target.Remove(dst)
		return err
	}
	if after, err := input.Stat(); err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return errors.New("исходный файл изменился во время копирования")
	}
	return nil
}

func visitTransferFiles(source, target *os.Root, src, dst string, expected fs.FileInfo, visit func(*os.File, *os.File) error) error {
	input, err := source.Open(src)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !os.SameFile(info, expected) {
		return errors.New("исходный объект изменился")
	}
	targetInfo, err := fileInfo(target, dst)
	if err != nil {
		return err
	}
	output, err := target.Open(dst)
	if err != nil {
		return err
	}
	defer output.Close()
	info, err = output.Stat()
	if err != nil || !os.SameFile(info, targetInfo) || info.IsDir() != expected.IsDir() {
		return errors.New("объект назначения изменился")
	}
	return visit(input, output)
}

func makeShareDirectory(root *os.Root, path string) error {
	parent, err := fileInfo(root, filepath.Dir(path))
	if err != nil {
		return err
	}
	return makeShareDirectoryWithParent(root, path, parent)
}

func makeShareDirectoryWithParent(root *os.Root, path string, parent fs.FileInfo) error {
	if err := root.Mkdir(path, 0700); err != nil {
		return err
	}
	dir, err := root.Open(path)
	if err == nil {
		err = inheritSharePermissions(dir, parent, parent.Mode()&(fs.ModePerm|fs.ModeSetgid))
		_ = dir.Close()
	}
	if err != nil {
		_ = root.Remove(path)
	}
	return err
}

func inheritSharePermissions(output *os.File, source fs.FileInfo, mode fs.FileMode) error {
	if err := preserveFileOwner(output, source); err != nil {
		return err
	}
	return output.Chmod(mode)
}

func finishShareWrite(output *os.File, input io.Reader) error {
	_, err := io.Copy(output, input)
	if err == nil {
		err = output.Sync()
	}
	return errors.Join(err, output.Close())
}

func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	s.fileWrites.Lock()
	defer s.fileWrites.Unlock()
	s.m.mu.Lock()
	root, err := s.fileShare(w, r, query.Get("share"))
	s.m.mu.Unlock()
	if err != nil || root == nil {
		if err != nil {
			answer(w, nil, err)
		}
		return
	}
	defer root.Close()
	if r.ContentLength > uploadLimit {
		http.Error(w, "размер файла превышает 1 ГБ", http.StatusRequestEntityTooLarge)
		return
	}
	ctl := http.NewResponseController(w)
	_ = ctl.SetReadDeadline(time.Now().Add(transferTimeout))
	_ = ctl.SetWriteDeadline(time.Now().Add(transferTimeout))
	err = storeUpload(root, query.Get("path"), query.Get("replace") == "1", r.Header.Get("If-Match"), http.MaxBytesReader(w, r.Body, uploadLimit))
	if err == nil {
		s.actionEvent("Файлы · %s · загрузка · %s", query.Get("share"), query.Get("path"))
	}
	answer(w, map[string]bool{"ok": err == nil}, err)
}

func storeUpload(root *os.Root, target string, replace bool, version string, input io.Reader) error {
	dst, info, err := fileOnRequest(root, target)
	if dst == "." || (replace && (err != nil || !info.Mode().IsRegular())) || (!replace && !errors.Is(err, fs.ErrNotExist)) {
		return errors.New("путь или режим перезаписи не подходит")
	}
	if version != "" && (!replace || version != fileVersion(info)) {
		return errors.New("файл уже изменился, откройте его заново")
	}
	stage, err := shareStage(root, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	temp := filepath.Join(stage, "upload")
	parent, err := fileInfo(root, filepath.Dir(dst))
	if err != nil {
		return err
	}
	owner := parent
	mode := owner.Mode().Perm() & 0666
	if replace {
		owner = info
		mode = info.Mode().Perm()
	}
	output, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := inheritSharePermissions(output, owner, mode); err != nil {
		_ = output.Close()
		return err
	}
	if err := finishShareWrite(output, input); err != nil {
		return fmt.Errorf("файл не сохранён: %w", err)
	}
	if replace {
		current, err := fileInfo(root, dst)
		if err != nil || !os.SameFile(info, current) || !info.ModTime().Equal(current.ModTime()) || info.Size() != current.Size() {
			return errors.New("файл изменился во время загрузки")
		}
		return root.Rename(temp, dst)
	}
	return renameShareNoReplace(root, temp, dst)
}
