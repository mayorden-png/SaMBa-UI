// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var stablePattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,6})\.(0|[1-9][0-9]{0,6})\.(0|[1-9][0-9]{0,6})$`)

func stableVersion(v string) bool { return stablePattern.MatchString(v) }
func versionAfter(x, y string) bool {
	if !stableVersion(x) || !stableVersion(y) {
		return false
	}
	a, z := strings.Split(x, "."), strings.Split(y, ".")
	for i := range a {
		l, _ := strconv.Atoi(a[i])
		r, _ := strconv.Atoi(z[i])
		if l != r {
			return l > r
		}
	}
	return false
}
func digest223(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }
func archiveName(now time.Time, plain bool) string {
	ext := ".hsbackup"
	if plain {
		ext = ".tar.gz"
	}
	return "SaMBa-UI_" + Version() + "_" + now.Local().Format("2006-01-02_15-04-05") + ext
}
func atomicPrivate(name string, b []byte) error {
	dir := filepath.Dir(name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("каталог должен быть закрытым (0700)")
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), name)
	}
	if err == nil {
		err = flushDir23(dir)
	}
	return err
}
func privateKey(dir string) (string, error) {
	file := filepath.Join(dir, "recovery.key")
	raw, e := os.ReadFile(file)
	if os.IsNotExist(e) {
		raw = make([]byte, 32)
		if _, e = rand.Read(raw); e != nil {
			return "", e
		}
		f, err := os.OpenFile(file, os.O_EXCL|os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			return "", err
		}
		if _, e = f.Write(raw); e == nil {
			e = f.Sync()
		}
		if err = f.Close(); e == nil {
			e = err
		}
		if e == nil {
			e = flushDir23(dir)
		}
	}
	stat, se := os.Lstat(file)
	if e != nil || se != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 || len(raw) != 32 {
		return "", errors.New("ключ страховочной копии недоступен")
	}
	defer clear(raw)
	return base64.RawStdEncoding.EncodeToString(raw), nil
}

type archiveInfo struct {
	Version string
	Created time.Time
	SHA256  string
	Files   map[string]string
}

var invalidArchive = errors.New("архив повреждён или имеет неподдерживаемый состав")

func packTar(v configBackup) ([]byte, error) {
	var buf bytes.Buffer
	zip := gzip.NewWriter(&buf)
	w := tar.NewWriter(zip)
	meta := archiveInfo{v.Version, v.Created, v.SHA256, map[string]string{}}
	for name, file := range v.Files {
		meta.Files[name] = file.SHA256
	}
	manifest, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	put := func(name string, raw []byte) error {
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0600, Size: int64(len(raw)), ModTime: v.Created, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		_, err := w.Write(raw)
		return err
	}
	if put("manifest.json", manifest) != nil || put("smb.conf", v.Config) != nil {
		return nil, invalidArchive
	}
	for name, f := range v.Files {
		if put(name, f.Data) != nil {
			return nil, invalidArchive
		}
	}
	if w.Close() != nil || zip.Close() != nil || buf.Len() > maxBackup {
		return nil, invalidArchive
	}
	return buf.Bytes(), nil
}

// Archives are never unpacked to paths from the client. A duplicate, a PAX
// override, a link, a second gzip stream or unlisted content fails the preview.
func readTar(blob []byte) (configBackup, error) {
	var v configBackup
	fail := func() (configBackup, error) { return configBackup{}, invalidArchive }
	if len(blob) > maxBackup {
		return fail()
	}
	r := bytes.NewReader(blob)
	zip, e := gzip.NewReader(r)
	if e != nil {
		return fail()
	}
	zip.Multistream(false)
	data, e := io.ReadAll(io.LimitReader(zip, maxBackup+1))
	if e != nil || zip.Close() != nil || r.Len() != 0 || len(data) > maxBackup || len(data) < 1024 || len(data)%512 != 0 || !allZero(data[len(data)-1024:]) {
		return fail()
	}
	stream := bytes.NewReader(data)
	tr := tar.NewReader(stream)
	allowed := map[string]bool{"manifest.json": true, "smb.conf": true, "web-accounts.json": true, "passdb.tdb": true, backupAccessName: true}
	entries := map[string][]byte{}
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil || h.Format != tar.FormatUSTAR || h.Typeflag != tar.TypeReg || h.Linkname != "" || h.Size < 1 || h.Size > maxBackup || h.Mode&07000 != 0 || !allowed[h.Name] || entries[h.Name] != nil {
			return fail()
		}
		raw, e := io.ReadAll(tr)
		if e != nil || int64(len(raw)) != h.Size {
			return fail()
		}
		entries[h.Name] = raw
	}
	if !allZero(data[len(data)-stream.Len():]) {
		return fail()
	}
	var meta archiveInfo
	if json.Unmarshal(entries["manifest.json"], &meta) != nil {
		return fail()
	}
	delete(entries, "manifest.json")
	v.Config = entries["smb.conf"]
	delete(entries, "smb.conf")
	if len(entries) != len(meta.Files) {
		return fail()
	}
	if len(entries) > 0 {
		v.Files = map[string]backupMember{}
	}
	for k, raw := range entries {
		v.Files[k] = backupMember{raw, meta.Files[k]}
	}
	v.Created, v.Version, v.SHA256 = meta.Created, meta.Version, meta.SHA256
	return validatePayload(v)
}
func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

func parseArchive(blob []byte, password string) (configBackup, error) {
	if bytes.HasPrefix(blob, []byte(backupFormat)) {
		return openBackup(blob, password)
	}
	if bytes.HasPrefix(blob, []byte{31, 139}) {
		return readTar(blob)
	}
	return configBackup{}, invalidArchive
}
func sealAndVerify(v configBackup, secret string) ([]byte, error) {
	data, e := json.Marshal(v)
	if e != nil || len(data) > maxBackup-128 {
		return nil, invalidArchive
	}
	defer clear(data)
	raw, e := encryptBackup(data, secret)
	if e != nil {
		return nil, e
	}
	check, e := openBackup(raw, secret)
	if e != nil || !bytes.Equal(check.Config, v.Config) {
		return nil, invalidArchive
	}
	return raw, nil
}
func (s *Server) guardCopyLocked(op string, raw []byte) (string, error) {
	root := filepath.Join(s.m.data, "safety")
	if e := os.MkdirAll(root, 0700); e != nil {
		return "", e
	}
	real, e := filepath.EvalSymlinks(root)
	if e != nil || real != root {
		return "", invalidArchive
	}
	st, e := os.Stat(root)
	if e != nil || st.Mode().Perm()&0077 != 0 {
		return "", errors.New("закройте доступ к каталогу страховки")
	}
	secret, e := privateKey(root)
	if e != nil {
		return "", e
	}
	now := time.Now()
	v := configBackup{Version: Version(), Created: now, Config: raw, SHA256: digest223(raw)}
	sealed, e := sealAndVerify(v, secret)
	if e != nil {
		return "", e
	}
	id := make([]byte, 8)
	if _, e = rand.Read(id); e != nil {
		return "", e
	}
	file := filepath.Join(root, op+"-"+hex.EncodeToString(id)+"-"+archiveName(now, false))
	if e = atomicPrivate(file, sealed); e != nil {
		return "", e
	}
	disk, e := os.ReadFile(file)
	if e != nil || digest223(disk) != digest223(sealed) {
		return "", invalidArchive
	}
	s.event("backup", "success", "Страховочная копия проверена", "")
	return file, nil
}
func (s *Server) restoreHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() {
		http.Error(w, "Только администратор", 403)
		return
	}
	var input struct {
		Blob                    []byte
		Password, Confirm, Mode string
	}
	select {
	case s.web.workers <- struct{}{}:
		defer func() { <-s.web.workers }()
	default:
		http.Error(w, "Панель занята", 429)
		return
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Blob) > maxBackup {
		answer(w, nil, invalidArchive)
		return
	}
	if bytes.HasPrefix(input.Blob, []byte(backupFormat)) && input.Password == "" {
		answer(w, map[string]bool{"encrypted": true}, nil)
		return
	}
	v, e := parseArchive(input.Blob, input.Password)
	if e != nil {
		s.event("restore", "error", "Проверка архива отклонена", "Не удалось подтвердить состав, пароль или контрольные суммы")
		answer(w, nil, invalidArchive)
		return
	}
	s.fileWrites.Lock()
	defer s.fileWrites.Unlock()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if input.Mode != "" && input.Mode != "access" && input.Mode != "full" {
		answer(w, nil, invalidArchive)
		return
	}
	plan, e := s.m.planRestore(v)
	plan.Mode = input.Mode
	if plan.Mode == "full" {
		if e == nil {
			e = s.inspectFull(r.Context(), v, &plan)
		}
		if e != nil {
			s.event("restore", "warning", "Проверка совместимости остановила полное восстановление", "")
			plan.Conflicts = []string{e.Error()}
			plan.ID = ""
			if input.Confirm != "" {
				answer(w, nil, e)
			} else {
				answer(w, plan, nil)
			}
			return
		}
	}
	if e != nil {
		s.event("restore", "warning", "Архив несовместим с текущими ресурсами", "Проверка перед записью")
		answer(w, nil, e)
		return
	}
	plan.ID = digest223([]byte(plan.Mode + plan.ID + digest223(input.Blob)))
	if input.Confirm != "" {
		if input.Confirm != plan.ID {
			answer(w, nil, errors.New("состояние изменилось, повторите просмотр"))
			return
		}
		if plan.Mode == "full" {
			e = s.restoreFull(r.Context(), v, plan)
		} else {
			e = s.applyPlan(plan)
		}
		if e != nil {
			s.event("restore", "error", "Не удалось восстановить публикации", "См. результат отката в журнале")
			answer(w, nil, e)
			return
		}
		if plan.Mode == "full" {
			s.event("restore", "success", "Конфигурация Samba4 восстановлена и проверена", "")
		} else {
			s.event("restore", "success", "Настройки публикаций SMB восстановлены", "")
		}
	}
	answer(w, plan, nil)
}

type restorePlan struct {
	Mode                         string
	Conflicts, Changes, Excluded []string
	reversible                   *fullPlan
	Version, Created, ID         string
	Entries, Resources           []string
	old, next                    []byte
}

func (m *Manager) planRestore(v configBackup) (restorePlan, error) {
	plan := restorePlan{Version: v.Version, ID: "", Changes: []string{"Правила чтения и записи действующих ресурсов"}, Excluded: []string{"Пользователи, файлы, сетевые параметры, сертификаты и доступ администратора"}}
	if plan.Version == "" {
		plan.Version = "Архив v1 · до 2.3.0"
	}
	plan.Created = "Дата отсутствует в архиве"
	if !v.Created.IsZero() {
		plan.Created = v.Created.Local().Format("02.01.2006 15:04:05 MST")
	}
	plan.Entries = []string{"smb.conf"}
	for key := range v.Files {
		plan.Entries = append(plan.Entries, key)
	}
	sort.Strings(plan.Entries)
	old, e := m.snapshot()
	if e != nil {
		return plan, e
	}
	doc, e := parse(old)
	if e != nil {
		return plan, e
	}
	source, e := parse(v.Config)
	if e != nil {
		return plan, e
	}
	if !m.preview {
		if e = m.checkLayout(); e != nil {
			return plan, e
		}
	}
	known, e := m.users()
	if e != nil {
		return plan, e
	}
	local := map[string]string{}
	for _, item := range doc.shares() {
		local[strings.ToLower(item.Name)] = item.Path
	}
	next := old
	seen := map[string]bool{}
	for _, item := range source.shares() {
		key := strings.ToLower(item.Name)
		if seen[key] || local[key] != item.Path || item.Path == "" {
			return plan, errors.New("пути или имена ресурсов отличаются от текущей установки")
		}
		seen[key] = true
		plan.Resources = append(plan.Resources, item.Name)
		item.Path = ""
		next, e = doc.edit(item, false, known, m.resolve)
		if e != nil {
			return plan, e
		}
		doc, e = parse(next)
		if e != nil {
			return plan, e
		}
	}
	if len(seen) != len(local) || len(local) == 0 {
		return plan, errors.New("набор публикаций несовместим")
	}
	plan.old, plan.next = old, next
	plan.ID = digest223([]byte(digest223(old) + digest223(next) + digest223(v.Config)))
	return plan, nil
}
func (s *Server) applyPlan(p restorePlan) error {
	s.m.guarded = true
	defer func() { s.m.guarded = false }()
	if _, e := s.guardCopyLocked("restore", p.old); e != nil {
		return e
	}
	apply := func() error { return s.m.commitPublicationLocked(p.old, p.next) }
	health := func() error {
		real, e := s.m.snapshot()
		if e != nil || !bytes.Equal(real, p.next) {
			return invalidArchive
		}
		if !s.m.preview {
			if _, e = s.m.master(); e != nil {
				return e
			}
			if _, e = command("testparm", "-s", s.m.conf); e != nil {
				return e
			}
		}
		return nil
	}
	return s.withRollback(p.old, p.next, apply, health)
}
func (s *Server) withRollback(old, next []byte, apply, health func() error) error {
	e := apply()
	if e == nil {
		e = health()
	}
	if e == nil {
		return nil
	}
	current, err := s.m.snapshot()
	if err == nil && bytes.Equal(current, next) {
		err = s.m.commitPublicationLocked(next, old)
	}
	after, verify := s.m.snapshot()
	if err != nil || verify != nil || !bytes.Equal(old, after) {
		s.event("rollback", "error", "Откат не подтверждён", "Требуется ручная проверка Samba")
		return errors.New("не удалось подтвердить возврат конфигурации")
	}
	s.event("rollback", "success", "Исходная конфигурация возвращена", "")
	return errors.New("изменения отменены: проверка публикаций не пройдена")
}

func flushDir23(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
