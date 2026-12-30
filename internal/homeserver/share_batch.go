// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxBatchItems = 40
const maxTransferEntries = 10000

type shareBatch struct {
	Action, Share, Path, TargetShare, TargetPath, Confirm string
	Names                                                 []string
}

type batchResult struct {
	Name  string `json:"name"`
	Error string `json:"error,omitempty"`
}

func batchNames(names []string) error {
	if len(names) == 0 || len(names) > maxBatchItems {
		return fmt.Errorf("выберите от 1 до %d объектов", maxBatchItems)
	}
	seen := map[string]bool{}
	for _, name := range names {
		rel, err := relativeFilePath(name)
		if err != nil || rel == "." || filepath.Base(rel) != rel || seen[strings.ToLower(rel)] {
			return errors.New("повтор или недопустимое имя файла в списке")
		}
		seen[strings.ToLower(rel)] = true
	}
	return nil
}

func shareDirectory(root *os.Root, path string) (string, error) {
	dir, info, err := fileOnRequest(root, path)
	if err != nil || !info.IsDir() {
		return "", errors.New("каталог недоступен")
	}
	return dir, nil
}

func (s *Server) batchFiles(w http.ResponseWriter, r *http.Request) {
	var req shareBatch
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	if err := batchNames(req.Names); err != nil {
		answer(w, nil, err)
		return
	}
	if req.Action != "copy" && req.Action != "move" && req.Action != "delete" {
		answer(w, nil, errors.New("неизвестная массовая операция"))
		return
	}
	if req.Action == "delete" && req.Confirm != "УДАЛИТЬ" {
		answer(w, nil, errors.New("для удаления введите УДАЛИТЬ"))
		return
	}
	s.fileWrites.Lock()
	defer s.fileWrites.Unlock()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	source, err := s.fileShare(w, r, req.Share)
	if err != nil || source == nil {
		if err != nil {
			answer(w, nil, err)
		}
		return
	}
	defer source.Close()
	directory, err := shareDirectory(source, req.Path)
	if err != nil {
		answer(w, nil, err)
		return
	}
	target, targetDir := source, directory
	if req.Action != "delete" {
		if req.TargetShare != req.Share {
			target, err = s.fileShare(w, r, req.TargetShare)
			if err != nil || target == nil {
				if err != nil {
					answer(w, nil, err)
				}
				return
			}
			defer target.Close()
		}
		targetDir, err = shareDirectory(target, req.TargetPath)
		if err != nil {
			answer(w, nil, err)
			return
		}
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(transferTimeout))
	ctx, cancel := context.WithTimeout(r.Context(), transferTimeout)
	defer cancel()
	results := make([]batchResult, 0, len(req.Names))
	success := 0
	for _, name := range req.Names {
		result := batchResult{Name: name}
		err := ctx.Err()
		if err == nil {
			err = transferBatchItem(ctx, source, target, req.Action, filepath.Join(directory, name), filepath.Join(targetDir, name), name)
		}
		if err != nil {
			result.Error = err.Error()
		} else {
			success++
		}
		results = append(results, result)
	}
	s.actionEvent("Файлы · %s · %s · выполнено %d из %d", req.Share, req.Action, success, len(results))
	answer(w, map[string]any{"results": results}, nil)
}

func transferBatchItem(ctx context.Context, source, target *os.Root, action, src, dst, name string) error {
	if source == target {
		return mutateShare(ctx, source, action, filepath.ToSlash(src), filepath.ToSlash(dst), name)
	}
	info, err := fileInfo(source, src)
	if err != nil {
		return err
	}
	if _, err := fileInfo(target, dst); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("назначение уже существует или недоступно")
	}
	if action == "copy" {
		return stageCopyBetween(ctx, source, target, src, dst, info)
	}
	before, err := transferTree(ctx, source, src)
	if err != nil {
		return err
	}
	if err := stageCopyBetween(ctx, source, target, src, dst, info); err != nil {
		return err
	}
	return retireCopiedSource(ctx, source, target, src, dst, before)
}

func retireCopiedSource(ctx context.Context, source, target *os.Root, src, dst string, before []transferEntry) error {
	if err := sameTransferTree(ctx, source, src, before); err != nil {
		return errors.New("копия сохранена. Исходный объект изменился и остался на месте")
	}

	stage, err := shareStage(source, filepath.Dir(src))
	if err != nil {
		return errors.New("копия сохранена. Исходный объект остался на месте")
	}
	retired := filepath.Join(stage, "move-original")
	if err := renameShareNoReplace(source, src, retired); err != nil {
		_ = source.Remove(stage)
		return errors.New("копия сохранена. Исходный объект не перемещён")
	}
	err = sameTransferTree(ctx, source, retired, before)
	if err == nil {
		err = moveStreamsMatch(ctx, source, target, retired, dst, before)
	}
	if err != nil {
		if restore := renameShareNoReplace(source, retired, src); restore != nil {
			return fmt.Errorf("копия сохранена. Исходный объект сохранён для восстановления в %s: %w", filepath.ToSlash(retired), err)
		}
		_ = source.Remove(stage)
		return fmt.Errorf("копия сохранена. Исходный объект возвращён на место: %w", err)
	}
	if err := source.RemoveAll(stage); err != nil {
		return fmt.Errorf("копия сохранена. Очистка временного каталога %s не завершена", filepath.ToSlash(stage))
	}
	return nil
}

func moveStreamsMatch(ctx context.Context, source, target *os.Root, from, to string, entries []transferEntry) error {
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		src, dst := filepath.Join(from, entry.path), filepath.Join(to, entry.path)
		if err := visitTransferFiles(source, target, src, dst, entry.info, verifySMBStreams); err != nil {
			return err
		}
	}
	return nil
}

type transferEntry struct {
	path string
	info fs.FileInfo
}

func transferTree(ctx context.Context, root *os.Root, parent string) ([]transferEntry, error) {
	if _, err := fileInfo(root, parent); err != nil {
		return nil, err
	}
	var files []transferEntry
	err := fs.WalkDir(root.FS(), filepath.ToSlash(parent), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(files) >= maxTransferEntries {
			return errors.New("слишком много объектов для одной операции")
		}
		relative, err := filepath.Rel(parent, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if relative != "." {
			if _, err := relativeFilePath(filepath.ToSlash(relative)); err != nil {
				return err
			}
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return errors.New("символические ссылки и специальные файлы недоступны")
		}
		files = append(files, transferEntry{relative, info})
		return nil
	})
	return files, err
}

func sameTransferTree(ctx context.Context, root *os.Root, parent string, before []transferEntry) error {
	current, err := transferTree(ctx, root, parent)
	if err != nil {
		return err
	}
	if len(current) == len(before) {
		for i, entry := range current {
			old := before[i]
			if entry.path != old.path || !os.SameFile(entry.info, old.info) ||
				entry.info.Size() != old.info.Size() || !entry.info.ModTime().Equal(old.info.ModTime()) ||
				entry.info.Mode() != old.info.Mode() {
				return errors.New("исходный объект изменился")
			}
		}
		return nil
	}
	return errors.New("исходный каталог изменился")
}

func (s *Server) archiveFiles(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	names := params["name"]
	if err := batchNames(names); err != nil {
		answer(w, nil, err)
		return
	}
	s.m.mu.Lock()
	root, err := s.fileShare(w, r, params.Get("share"))
	s.m.mu.Unlock()
	if err != nil || root == nil {
		if err != nil {
			answer(w, nil, err)
		}
		return
	}
	defer root.Close()
	folder, err := shareDirectory(root, params.Get("path"))
	if err != nil {
		answer(w, nil, err)
		return
	}
	var entries []transferEntry
	for _, name := range names {
		tree, err := transferTree(r.Context(), root, filepath.Join(folder, name))
		if err != nil || len(entries)+len(tree) > maxTransferEntries {
			answer(w, nil, errors.New("не удалось подготовить список объектов архива"))
			return
		}
		for _, entry := range tree {
			entry.path = filepath.Join(name, entry.path)
			entries = append(entries, entry)
		}
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(transferTimeout))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "samba-files.zip"}))
	z := zip.NewWriter(w)
	for _, entry := range entries {
		if err := writeArchiveEntry(r.Context(), z, root, folder, entry); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if err := z.Close(); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func writeArchiveEntry(ctx context.Context, z *zip.Writer, root *os.Root, folder string, entry transferEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	header, err := zip.FileInfoHeader(entry.info)
	if err != nil {
		return err
	}
	header.Name = filepath.ToSlash(entry.path)
	local := filepath.Join(folder, entry.path)
	if entry.info.IsDir() {
		header.Name += "/"
		_, err := z.CreateHeader(header)
		return err
	}
	file, err := root.Open(local)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, entry.info) {
		return errors.New("файл изменился")
	}
	header.Method = zip.Store
	writer, err := z.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = io.Copy(writer, file)
	return err
}
