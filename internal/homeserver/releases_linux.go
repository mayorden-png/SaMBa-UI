//go:build linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func (s *Server) updateRoot() string { return filepath.Join(s.m.data, "maintenance") }
func (s *Server) updateFlags() switchFlags {
	s.product.mu.Lock()
	defer s.product.mu.Unlock()
	return s.product.view.Flags
}
func (s *Server) updateStatus() updateView {
	s.product.mu.Lock()
	defer s.product.mu.Unlock()
	return s.product.view
}
func (s *Server) setResult(status, message string, rel Publication) {
	s.product.mu.Lock()
	defer s.product.mu.Unlock()
	u := &s.product.view
	u.Status = status
	u.State = message
	u.Available = rel.Version
	u.Notes = rel.Changes
}

var repoPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$")

func (s *Server) enableMonitor() {
	dir := s.updateRoot()
	s.product.view = updateView{Flags: switchFlags{Check: true}, Current: Version(), State: "Источник релизов не задан", Status: "unconfigured"}
	if !s.adminManagement || s.m.preview || ActiveProfile.Data == "" {
		return
	}
	if e := initPrivate(dir); e != nil {
		s.product.view.State = "Нет защищённого хранилища"
		return
	}
	u := &s.product.view
	s.product.base = filepath.Clean(filepath.Join(s.m.data, "..", "..", "..", "lib", "homeserver-ui"))
	// The trust root belongs to the installation, never to the downloaded release.
	s.product.key = readLabel(filepath.Join(s.m.data, "release.pub"))
	if !repoPattern.MatchString(ActiveProfile.Repository) {
		return
	}
	u.Link = "https://github.com/" + ActiveProfile.Repository
	if _, e := encodedKey(s.product.key); e != nil {
		u.State = "Нет ключа издателя"
		return
	}
	s.product.feed = "https://api.github.com/repos/" + ActiveProfile.Repository + "/releases/latest"
	readPrivate := func(name string, v any) {
		raw, e := os.ReadFile(filepath.Join(dir, name))
		if e == nil {
			_ = json.Unmarshal(raw, v)
		}
	}
	readPrivate("switches.json", &u.Flags)
	readPrivate("checked.json", &u.Last)
	if u.Flags.Install {
		u.Flags.Check = true
	}
	u.Next = u.Last.Add(24 * time.Hour)
	u.Status = "idle"
	u.State = "Готово к проверке"
	go s.watchVersions()
}
func (s *Server) watchVersions() {
	for {
		v := s.updateStatus()
		if v.Flags.Check && !v.Next.After(time.Now()) {
			_ = s.updateWork(context.Background(), "auto", "")
		}
		time.Sleep(time.Minute)
	}
}
func (s *Server) releaseAPI(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() {
		http.Error(w, "Только администратор", 403)
		return
	}
	if r.Method == "POST" {
		var req struct {
			Action, Version string
			Check, Install  *bool
		}
		if e := decode(r, &req); e != nil {
			answer(w, nil, e)
			return
		}
		if req.Action == "preferences" {
			if req.Check == nil || req.Install == nil || *req.Install && !*req.Check || s.product.feed == "" {
				answer(w, nil, errors.New("укажите источник и оба параметра"))
				return
			}
			v := switchFlags{*req.Check, *req.Install}
			data, _ := json.Marshal(v)
			s.product.mu.Lock()
			e := atomicPrivate(filepath.Join(s.updateRoot(), "switches.json"), data)
			if e == nil {
				s.product.view.Flags = v
			}
			s.product.mu.Unlock()
			if e != nil {
				answer(w, nil, errors.New("настройки не сохранены"))
				return
			}
			s.event("update", "info", "Параметры обновлений сохранены", "")
		} else {
			if req.Action != "check" && req.Action != "install" {
				answer(w, nil, errors.New("неизвестное действие"))
				return
			}
			if req.Action == "install" && (!stableVersion(req.Version) || s.updateStatus().Available != req.Version) {
				answer(w, nil, errors.New("сначала проверьте наличие версии"))
				return
			}
			if e := s.updateWork(context.Background(), req.Action, req.Version); e != nil {
				answer(w, nil, e)
				return
			}
		}
	}
	answer(w, s.updateStatus(), nil)
}

var httpReleases = &http.Client{Timeout: 75 * time.Second, CheckRedirect: func(r *http.Request, prev []*http.Request) error {
	if len(prev) > 4 || r.URL.Scheme != "https" || r.URL.User != nil {
		return errors.New("переадресация отклонена")
	}
	switch r.URL.Hostname() {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github.com":
		return nil
	}
	return errors.New("недопустимый адрес ресурса")
}}

func fetch230(ctx context.Context, href string, w io.Writer, max int64) error {
	req, e := http.NewRequestWithContext(ctx, "GET", href, nil)
	if e != nil {
		return e
	}
	req.Header.Set("User-Agent", "HomeServer-SaMBa-UI/"+Version())
	resp, e := httpReleases.Do(req)
	if e != nil {
		return errors.New("нет соединения с GitHub")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > max {
		return fmt.Errorf("GitHub: HTTP %d или недопустимый размер ответа", resp.StatusCode)
	}
	n, e := io.Copy(w, io.LimitReader(resp.Body, max+1))
	if e != nil || n == 0 || n > max {
		return errors.New("загрузка не завершена")
	}
	return nil
}
func latestStable(ctx context.Context, endpoint, pin string) (Publication, string, error) {
	var rel Publication
	var item struct {
		Tag     string `json:"tag_name"`
		Preview bool   `json:"prerelease"`
		Draft   bool   `json:"draft"`
	}
	var body strings.Builder
	if e := fetch230(ctx, endpoint, &body, 512<<10); e != nil {
		return rel, "", e
	}
	if json.Unmarshal([]byte(body.String()), &item) != nil || item.Draft || item.Preview || !strings.HasPrefix(item.Tag, "v") || !stableVersion(item.Tag[1:]) {
		return rel, "", errors.New("нет стабильного релиза")
	}
	addr, _ := url.Parse(endpoint)
	repo := strings.TrimSuffix(strings.TrimPrefix(addr.Path, "/repos/"), "/releases/latest")
	if !repoPattern.MatchString(repo) {
		return rel, "", invalidArchive
	}
	root := "https://github.com/" + repo + "/releases/download/" + item.Tag + "/"
	var files [2][]byte
	for i, name := range []string{"release.json", "release.sig"} {
		body.Reset()
		if e := fetch230(ctx, root+name, &body, maxMeta); e != nil {
			return rel, "", e
		}
		files[i] = []byte(body.String())
	}
	rel, e := verifyPublication(files[0], files[1], pin)
	if e == nil && "v"+rel.Version != item.Tag {
		e = errors.New("подписанная версия не совпадает с тегом")
	}
	return rel, root, e
}
func (s *Server) updateWork(parent context.Context, action, version string) (err error) {
	service := &s.product
	if !service.busy.TryLock() {
		return errors.New("операция уже выполняется")
	}
	defer service.busy.Unlock()
	if service.feed == "" {
		return errors.New("укажите репозиторий и доверенный ключ при установке")
	}
	ctx, cancel := context.WithTimeout(parent, 6*time.Minute)
	defer cancel()
	step := "check"
	defer func() {
		if err != nil {
			s.setResult("error", "Обновление не применялось · "+err.Error(), Publication{})
			s.event(step, "error", "Операция обновления прервана", err.Error()+". Активная версия сохранена, откат не требовался.")
		}
	}()
	now := time.Now()
	s.product.mu.Lock()
	service.view.Last = now
	service.view.Next = now.Add(24 * time.Hour)
	s.product.mu.Unlock()
	stamp, _ := json.Marshal(now)
	if atomicPrivate(filepath.Join(s.updateRoot(), "checked.json"), stamp) != nil {
		return errors.New("не удалось сохранить время проверки")
	}
	s.event(step, "info", "Запрошены стабильные выпуски GitHub", "")
	rel, root, e := latestStable(ctx, service.feed, service.key)
	if e != nil {
		return e
	}
	s.event("signature", "success", "Подпись метаданных подтверждена", "")
	s.event("compatibility", "success", "Совместимый выпуск для linux/"+runtime.GOARCH, "")
	if !versionAfter(rel.Version, Version()) {
		s.setResult("current", "Установлена актуальная версия", Publication{})
		s.event("check", "success", "Новых версий нет", "")
		return nil
	}
	s.setResult("available", "Доступна версия "+rel.Version, rel)
	s.event("update", "info", "Найдена версия "+rel.Version, "")
	notice, _ := json.Marshal(rel)
	if atomicPrivate(filepath.Join(s.updateRoot(), "available.json"), notice) != nil {
		return errors.New("сбой локального хранилища")
	}
	if action == "check" || action == "auto" && !s.updateFlags().Install {
		return nil
	}
	if action == "install" && rel.Version != version {
		return errors.New("состав релиза изменился, повторите просмотр")
	}
	return s.receivePackage(ctx, rel, root, &step)
}
func (s *Server) receivePackage(ctx context.Context, rel Publication, root string, step *string) error {
	st := &s.product
	if healthCheckManaged(st.base, s.m.data) != nil {
		return errors.New("обновление требует независимой службы запуска")
	}
	*step = "download"
	if e := reserve230(st.base, 2*uint64(rel.Assets[nativePanel()].Size+rel.Assets["source.zip"].Size)+64<<20); e != nil {
		return errors.New("недостаточно места для загрузки, страховки и отката")
	}
	tmp, e := os.MkdirTemp(st.base, ".download-")
	if e != nil {
		return errors.New("не удалось создать временный каталог")
	}
	defer os.RemoveAll(tmp)
	for _, file := range []string{"release.json", "release.sig", nativePanel(), "source.zip"} {
		limit := int64(maxMeta)
		if a, ok := rel.Assets[file]; ok {
			limit = a.Size
		}
		out, e := os.OpenFile(filepath.Join(tmp, file), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return errors.New("не удалось записать пакет")
		}
		e = fetch230(ctx, root+file, out, limit)
		ce := out.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return errors.New("ошибка записи пакета")
		}
	}
	s.event("download", "success", "Загружены программа и архив исходников", "")
	*step = "integrity"
	verified, e := checkFolder(tmp, st.key)
	if e != nil || verified.Version != rel.Version {
		return errors.New("отклонены подпись, платформа или содержимое пакета")
	}
	s.event(*step, "success", "Подпись и SHA-256 файлов совпадают", "")
	lock, e := fileLock(filepath.Join(st.base, "deploy.lock"))
	if e != nil {
		return errors.New("уже запущено другое обновление")
	}
	defer lock.Close()
	*step = "backup"
	s.fileWrites.Lock()
	defer s.fileWrites.Unlock()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	old, e := s.m.snapshot()
	if e != nil {
		return errors.New("не прочитана действующая конфигурация")
	}
	if _, e = s.guardCopyLocked("update-"+Version(), old); e != nil {
		return errors.New("страховочная копия не подтверждена")
	}
	*step = "install"
	if e = buildStage(st.base, s.m.data, tmp, false); e != nil {
		return errors.New("подготовка версии отклонена")
	}
	s.event(*step, "info", "Перезапуск только панели · "+rel.Version, "")
	if e = notifyService(st.base); e != nil {
		return errors.New("нет подтверждения от службы запуска")
	}
	s.setResult("pending", "Проверка запуска новой версии", rel)
	return nil
}

func healthCheckManaged(base, data string) error {
	if _, e := workerPid(base); e != nil {
		return e
	}
	return nil
}
func notifyService(base string) error {
	pid, e := workerPid(base)
	if e != nil {
		return e
	}
	return syscall.Kill(pid, syscall.SIGHUP)
}
