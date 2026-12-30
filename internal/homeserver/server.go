// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed static/*
var static embed.FS

type Server struct {
	product         productState
	m               *Manager
	hash            [32]byte
	host            string
	mu              sync.Mutex
	window          time.Time
	failures        int
	source          string
	writes          bool
	adminManagement bool
	trial           *mediaTrial
	web             *webAuth
	certClients     map[netip.Addr]bool
	httpClients     map[netip.Addr]bool

	dashboard   dashboardTelemetry
	panelExpiry atomic.Int64
	presence    clientActivity
	journal     panelJournal
	fileWrites  sync.Mutex
}

// InitKey generates a high-entropy operator credential and stores only its hash.
func InitKey(path string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	key := hex.EncodeToString(raw)
	hash := sha256.Sum256([]byte(key))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if err := writeFile(file, []byte(hex.EncodeToString(hash[:])+"\n")); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return key, nil
}

func NewServer(m *Manager, host, keyFile string) (*Server, error) {
	address, _, err := net.SplitHostPort(host)
	if err != nil || address != "127.0.0.1" {
		return nil, errors.New("панель может слушать только IPv4 loopback")
	}
	info, err := os.Lstat(keyFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 80 ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("не найден защищённый файл ключа панели")
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	hash, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(hash) != 32 {
		return nil, errors.New("файл ключа панели повреждён")
	}
	s := &Server{m: m, host: host, writes: m.preview}
	copy(s.hash[:], hash)
	return s, nil
}

// EnableWrites must be called explicitly before starting a router pilot.
func (s *Server) EnableWrites() {
	if s.certClients == nil && s.httpClients == nil && (s.web == nil || !s.web.singleAdmin) {
		s.writes = true
	}
}

func (s *Server) EnableAdminManagement() error {
	listener, _, err := net.SplitHostPort(s.host)
	if err != nil || listener != "127.0.0.1" || s.web == nil || !s.web.singleAdmin || s.trial != nil {
		return errors.New("управление требует HTTPS через локальный SSH-туннель")
	}
	s.adminManagement, s.writes = true, true
	return nil
}

func (s *Server) singleAdminEditing() bool {
	return s.web != nil && s.web.singleAdmin && s.writes && (s.m.preview || s.adminManagement)
}

// SetSourceArchive enables the AGPL corresponding-source download.
func (s *Server) SetSourceArchive(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("архив соответствующих исходников недоступен")
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	var license, entrypoint bool
	for _, file := range z.File {
		license = license || file.Name == "LICENSE"
		entrypoint = entrypoint || file.Name == "cmd/homeserver-smb-ui/main.go"
	}
	if !license || !entrypoint {
		return errors.New("архив должен содержать лицензию и исходники этой сборки")
	}
	s.source = path
	return nil
}

func (s *Server) HTTP() http.Handler {
	return s.httpForAdminHost("")
}

// PrivateAdminHTTP shares the session and Samba manager with the SSH listener.
// The caller binds this handler to the separately configured LAN TLS socket.
func (s *Server) PrivateAdminHTTP(name string) (http.Handler, error) {
	if !s.adminManagement || !validDomainName(name) {
		return nil, errors.New("прямой HTTPS требует режима администратора и корректного имени")
	}
	return s.httpForAdminHost(net.JoinHostPort(name, directPort)), nil
}

func (s *Server) httpForAdminHost(privateHost string) http.Handler {
	mux := http.NewServeMux()
	s.registerProduct(mux)
	assets, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServer(http.FS(assets)))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("Content-Type", "image/x-icon")
		http.ServeFileFS(w, r, assets, "favicon.ico")
	})
	if s.httpClients != nil || s.web != nil && s.web.singleAdmin {
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/dashboard/", http.StatusFound)
		})
	}
	mux.HandleFunc("GET /source.zip", func(w http.ResponseWriter, r *http.Request) {
		if s.source == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="homeserver-smb-ui-source.zip"`)
		http.ServeFile(w, r, s.source)
	})
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("GET /api/dashboard", s.dashboardState)
	mux.HandleFunc("GET /api/dashboard/live", s.dashboardLive)
	mux.HandleFunc("GET /api/presence", s.panelPresence)
	mux.HandleFunc("GET /api/log", s.logs)
	mux.HandleFunc("GET /api/files", s.listFiles)
	mux.HandleFunc("GET /api/files/download", s.downloadFile)
	mux.HandleFunc("POST /api/files", s.changeFiles)
	mux.HandleFunc("POST /api/files/batch", s.batchFiles)
	mux.HandleFunc("GET /api/files/archive", s.archiveFiles)
	mux.HandleFunc("POST /api/files/upload", s.uploadFile)
	mux.HandleFunc("POST /api/backup", s.backup)
	mux.HandleFunc("POST /api/backup/download", s.downloadBackup)
	mux.HandleFunc("POST /api/backup/restore", s.restoreHTTP)
	mux.HandleFunc("POST /api/share", s.share)
	mux.HandleFunc("POST /api/share/unpublish", s.unpublish)
	mux.HandleFunc("POST /api/share/publication", s.publication)
	mux.HandleFunc("POST /api/share/details", s.shareDetails)
	mux.HandleFunc("GET /api/media", s.mediaDirectories)
	mux.HandleFunc("POST /api/media", s.mediaDirectories)
	mux.HandleFunc("POST /api/media/folder", s.mediaFolder)
	mux.HandleFunc("GET /api/media/test", s.mediaTrialStatus)
	mux.HandleFunc("POST /api/media/test", s.mediaTrialAction)
	mux.HandleFunc("POST /api/account", s.account)
	mux.HandleFunc("GET /api/lab/users", s.labUsers)
	mux.HandleFunc("POST /api/rights", s.changeRights)
	mux.HandleFunc("GET /api/rights/check", s.checkReadAccess)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		remote, _, err := net.SplitHostPort(r.RemoteAddr)
		if s.certClients != nil || s.httpClients != nil {
			ip, ipErr := netip.ParseAddr(remote)
			ip = ip.Unmap()
			allowed := s.httpClients[ip] ||
				s.certClients[ip] && r.TLS != nil && len(r.TLS.VerifiedChains) > 0
			if err != nil || ipErr != nil || r.Host != s.host || !allowed {
				http.Error(w, "доступ к панели запрещён", http.StatusForbidden)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "панель запущена для просмотра", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
			return
		}
		if s.web != nil {
			ip, ipErr := netip.ParseAddr(remote)
			source := ip.Unmap()
			host, allowed := s.host, s.web.clients[source]
			if privateHost != "" {
				host = privateHost
				allowed = permitted(source)
			} else if ActiveProfile.HTTPS != "" && s.web.singleAdmin && s.host == ActiveProfile.HTTPS {
				allowed = permitted(source)
			}
			if err != nil || ipErr != nil || r.TLS == nil || r.Host != host || !allowed {
				http.Error(w, "доступ к панели запрещён", http.StatusForbidden)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				if !verifiedAction(r, "https://"+host) {
					http.Error(w, "источник запроса не подтверждён", http.StatusForbidden)
					return
				}
				if r.URL.Path == "/api/backup/restore" {
					r.Body = http.MaxBytesReader(w, r.Body, 24<<20)
				} else if r.URL.Path != "/api/files/upload" {
					r.Body = http.MaxBytesReader(w, r.Body, 8192)
				}
			}
			if r.Method == http.MethodPost && r.URL.Path == "/api/login" {
				mon := &authResult{ResponseWriter: w}
				s.web.login(mon, r, ip.Unmap())
				if mon.code >= 400 {
					s.event("auth", "warning", "Вход в панель отклонён", "")
				} else {
					s.event("auth", "success", "Администратор вошёл в панель", "")
				}
				return
			}
			visitor := s.web.sessionUser(r)
			if s.web.singleAdmin && r.Method == http.MethodGet && r.URL.Path == "/api/session" {
				answer(w, map[string]any{"administrator": visitor, "writes": visitor != "" && s.writes}, nil)
				return
			}
			publicDashboard := s.web.singleAdmin && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				(r.URL.Path == "/api/dashboard" || r.URL.Path == "/api/dashboard/live" || r.URL.Path == "/api/presence")
			if strings.HasPrefix(r.URL.Path, "/api/") && visitor == "" && !publicDashboard {
				http.Error(w, "требуется вход", http.StatusUnauthorized)
				return
			}
			if r.Method == http.MethodPost && r.URL.Path == "/api/logout" {
				s.web.logout(w, r)
				if visitor != "" {
					s.event("auth", "info", "Сеанс администратора завершён", "")
				}
				return
			}
			if r.Method == http.MethodPost && r.URL.Path == "/api/password" {
				if s.web.singleAdmin && !s.writes {
					http.Error(w, "панель запущена для просмотра", http.StatusForbidden)
					return
				}
				mon := &authResult{ResponseWriter: w}
				s.web.changePassword(mon, r, ip.Unmap())
				if mon.code >= 400 {
					s.event("security", "warning", "Изменение данных входа отклонено", "")
				} else {
					s.event("security", "success", "Обновлены данные входа администратора", "")
				}
				return
			}
			trialAction := s.trial != nil && (r.URL.Path == "/api/media/test" || r.URL.Path == "/api/media/folder")
			if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.writes && !trialAction {
				http.Error(w, "панель запущена для просмотра", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
			return
		}
		if err != nil || r.Host != s.host || !net.ParseIP(remote).IsLoopback() {
			http.Error(w, "доступ через локальный SSH-туннель", http.StatusForbidden)
			return
		}
		if !s.allowed(w, r) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.writes {
				http.Error(w, "панель запущена для просмотра", http.StatusForbidden)
				return
			}
			if !verifiedAction(r, "http://"+s.host) {
				http.Error(w, "источник запроса не подтверждён", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
		}
		mux.ServeHTTP(w, r)
	})
}

func verifiedAction(r *http.Request, origin string) bool {
	content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	expected := "application/json"
	if r.URL.Path == "/api/files/upload" {
		expected = "application/octet-stream"
	}
	return r.Header.Get("Origin") == origin && r.Header.Get("X-HomeServer-Action") == "1" && content == expected
}

func (s *Server) allowed(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.window) > time.Minute {
		s.window = time.Now()
		s.failures = 0
	}
	if s.failures >= 10 {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "слишком много попыток", http.StatusTooManyRequests)
		return false
	}
	user, key, ok := r.BasicAuth()
	sum := sha256.Sum256([]byte(key))
	if ok && user == "operator" && len(key) == 64 && subtle.ConstantTimeCompare(sum[:], s.hash[:]) == 1 {
		return true
	}
	if ok {
		s.failures++
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="SaMBa UI", charset="UTF-8"`)
	http.Error(w, "требуется ключ администратора", http.StatusUnauthorized)
	return false
}

func decode(r *http.Request, dst any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return errors.New("некорректный запрос")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("ожидался один JSON-объект")
	}
	return nil
}

func answer(w http.ResponseWriter, value any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		value = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) state(w http.ResponseWriter, _ *http.Request) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	raw, err := s.m.snapshot()
	if err != nil {
		answer(w, nil, err)
		return
	}
	doc, err := parse(raw)
	if err != nil {
		answer(w, nil, err)
		return
	}
	accounts, err := s.m.users()
	if err != nil {
		answer(w, nil, err)
		return
	}
	list := make([]string, 0, len(accounts))
	for name := range accounts {
		list = append(list, name)
	}
	sort.Strings(list)
	status := monitor(s.m)
	answer(w, map[string]any{
		"preview": s.m.preview, "read_only": !s.writes, "media": s.m.root, "shares": doc.shares(), "users": list, "monitor": status,
		"portable_backup": s.web != nil && s.m.preview, "certificate_viewer": s.certClients != nil,
	}, nil)
}

func (s *Server) backup(w http.ResponseWriter, r *http.Request) {
	if s.adminManagement {
		http.Error(w, "используйте зашифрованную резервную копию", http.StatusForbidden)
		return
	}
	if err := decode(r, &struct{}{}); err != nil {
		answer(w, nil, err)
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	raw, err := s.m.snapshot()
	if err != nil {
		answer(w, nil, err)
		return
	}
	file, err := s.m.backup(raw)
	answer(w, map[string]string{"file": file}, err)
}

func (s *Server) share(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Share
		Create bool `json:"create"`
	}
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	err := s.m.changeShare(req.Share, req.Create)
	if err == nil {
		s.actionEvent("Настроена публикация · %s", req.Name)
	}
	answer(w, map[string]bool{"ok": true}, err)
}

func (s *Server) unpublish(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() && (s.web == nil || !s.m.preview) {
		http.Error(w, "снятие публикации недоступно", http.StatusForbidden)
		return
	}
	var req struct{ Name string }
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	err := s.m.changePublication(func(doc document) ([]byte, error) {
		return doc.removePublication(req.Name)
	})
	if err == nil {
		s.actionEvent("Снята публикация · %s", req.Name)
	}
	answer(w, map[string]bool{"ok": true}, err)
}

func (s *Server) shareDetails(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() {
		http.Error(w, "изменение публикации недоступно", http.StatusForbidden)
		return
	}
	var req struct{ Name, NewName, Path, Description string }
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	err := s.m.changePublication(func(doc document) ([]byte, error) {
		section, ok := doc.section(req.Name)
		if !ok {
			return nil, errors.New("ресурс не найден")
		}
		current := doc.settings(section)
		type change struct{ action, value string }
		var changes []change
		if req.Description != current["comment"] {
			changes = append(changes, change{"describe", req.Description})
		}
		if req.Path != current["path"] {
			if _, err := s.m.resolve(current["path"]); err != nil {
				return nil, errors.New("сначала восстановите доступ к исходному каталогу")
			}
			path, err := s.m.resolve(req.Path)
			if err != nil {
				return nil, err
			}
			if err := doc.checkOverlap(req.Name, path); err != nil {
				return nil, err
			}
			changes = append(changes, change{"relocate", path})
		}
		if req.Name != req.NewName {
			changes = append(changes, change{"rename", req.NewName})
		}
		var raw []byte
		for _, line := range doc.lines {
			raw = append(raw, line.raw...)
		}
		for _, edit := range changes {
			var err error
			raw, err = doc.updatePublication(req.Name, edit.action, edit.value)
			if err != nil {
				return nil, err
			}
			doc, err = parse(raw)
			if err != nil {
				return nil, err
			}
		}
		return raw, nil
	})
	if err == nil {
		s.actionEvent("Изменены параметры публикации · %s → %s", req.Name, req.NewName)
	}
	answer(w, map[string]bool{"ok": true}, err)
}

func (s *Server) publication(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() && (s.web == nil || !s.m.preview) {
		http.Error(w, "изменение публикации недоступно", http.StatusForbidden)
		return
	}
	var req struct{ Name, Action, Value string }
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	err := s.m.changePublication(func(doc document) ([]byte, error) {
		if req.Action == "relocate" {
			path, err := s.m.resolve(req.Value)
			if err != nil {
				return nil, err
			}
			if err := doc.checkOverlap(req.Name, path); err != nil {
				return nil, err
			}
			for _, share := range doc.shares() {
				if strings.EqualFold(share.Name, req.Name) {
					if _, err := s.m.resolve(share.Path); err != nil {
						return nil, errors.New("сначала восстановите доступ к исходному каталогу")
					}
				}
			}
			req.Value = path
		}
		return doc.updatePublication(req.Name, req.Action, req.Value)
	})
	if err == nil {
		s.actionEvent("Публикация · %s · %s", req.Name, req.Action)
	}
	answer(w, map[string]bool{"ok": true}, err)
}

func (s *Server) mediaFolder(w http.ResponseWriter, r *http.Request) {
	if s.web == nil || !s.web.singleAdmin || (!s.singleAdminEditing() && s.trial == nil) {
		http.Error(w, "доступно только администратору лабораторной копии", http.StatusForbidden)
		return
	}
	var req folderChange
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	if s.trial != nil {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		updated, err := s.trial.changeFolderLocked(req)
		answer(w, map[string]string{"path": updated}, err)
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	updated, err := s.m.changeMediaFolderLocked(req)
	answer(w, map[string]string{"path": updated}, err)
}

func (s *Server) mediaTrialStatus(w http.ResponseWriter, _ *http.Request) {
	if s.trial == nil {
		http.Error(w, "тест MEDIA отключён", http.StatusForbidden)
		return
	}
	status, err := s.trial.state()
	answer(w, status, err)
}

func (s *Server) mediaTrialAction(w http.ResponseWriter, r *http.Request) {
	if s.trial == nil {
		http.Error(w, "тест MEDIA отключён", http.StatusForbidden)
		return
	}
	var req struct{ Action string }
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	answer(w, map[string]bool{"ok": true}, s.trial.lifecycle(req.Action))
}

func (s *Server) CleanupMediaTrial() error {
	if s.trial == nil {
		return nil
	}
	return s.trial.lifecycle("cleanup")
}

func (s *Server) mediaDirectories(w http.ResponseWriter, r *http.Request) {
	if s.web == nil || (!s.m.preview && !s.adminManagement) {
		http.Error(w, "каталоги для управления недоступны", http.StatusForbidden)
		return
	}
	name := r.URL.Query().Get("path")
	if name == "" {
		name = "."
	}
	if !validMediaPath(name) {
		answer(w, nil, errors.New("недопустимый путь MEDIA"))
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	root, err := s.m.openMediaRoot()
	if err != nil {
		answer(w, nil, err)
		return
	}
	defer root.Close()
	if name != "." {
		if _, err := s.m.resolve(filepath.Join(s.m.root, filepath.FromSlash(name))); err != nil {
			answer(w, nil, err)
			return
		}
	}
	if r.Method == http.MethodPost {
		if !s.m.preview {
			if err := s.m.requireMediaMount(); err != nil {
				answer(w, nil, err)
				return
			}
		}
		var req struct{ Name string }
		if err := decode(r, &req); err != nil || !safeName.MatchString(req.Name) {
			answer(w, nil, errors.New("недопустимое имя каталога"))
			return
		}
		err := root.Mkdir(filepath.Join(filepath.FromSlash(name), req.Name), 0750)
		if err != nil {
			err = errors.New("не удалось создать каталог")
		}
		answer(w, map[string]bool{"ok": true}, err)
		return
	}
	dir, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		answer(w, nil, errors.New("каталог недоступен"))
		return
	}
	defer dir.Close()
	names := make([]string, 0)
	notEmpty := false
	for {
		entries, err := dir.ReadDir(128)
		notEmpty = notEmpty || len(entries) > 0
		for _, entry := range entries {
			if entry.IsDir() && validMediaPath(entry.Name()) {
				names = append(names, entry.Name())
			}
		}
		if err != nil && err != io.EOF || len(names) > 512 {
			answer(w, nil, errors.New("не удалось прочитать каталог или превышен лимит папок"))
			return
		}
		if err == io.EOF {
			break
		}
	}
	sort.Strings(names)
	answer(w, map[string]any{"names": names, "path": filepath.Join(s.m.root, filepath.FromSlash(name)), "not_empty": notEmpty}, nil)
}

func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   string `json:"action"`
		User     string `json:"user"`
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
		Target   string `json:"target"`
	}
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	if req.Action == "enroll" && s.adminManagement && !s.m.preview {
		req.User = strings.ToLower(req.User)
	}
	var err error
	if s.web != nil && s.web.singleAdmin && s.m.preview {
		err = s.m.labAccountChange(req.Action, req.User, req.Target, req.Password, req.Confirm)
	} else {
		confirmed := req.Password == req.Confirm
		if req.Action == "delete" {
			confirmed = req.Password == "" && req.Confirm == req.User
		}
		if s.adminManagement && (protectedSambaUser(req.User) || req.Target != "" || !confirmed) {
			answer(w, nil, errors.New("учётная запись защищена или параметры операции неверны"))
			return
		}
		err = s.m.account(req.Action, req.User, req.Password, s.adminManagement && s.isPanelAdmin(r))
	}
	if err == nil {
		s.actionEvent("Учётная запись SMB · %s · %s", req.User, req.Action)
	}
	answer(w, map[string]bool{"ok": true}, err)
}

func (s *Server) labUsers(w http.ResponseWriter, _ *http.Request) {
	if s.web == nil || !s.web.singleAdmin {
		http.Error(w, "доступно в лаборатории", http.StatusForbidden)
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.adminManagement && !s.m.preview {
		list, err := s.m.routerAccounts()
		answer(w, list, err)
		return
	}
	list := make([]sambaAccountStatus, 0, len(s.m.labAccounts))
	for name, account := range s.m.labAccounts {
		list = append(list, sambaAccountStatus{name, account.Disabled, account.Protected})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	answer(w, list, nil)
}

func (s *Server) changeRights(w http.ResponseWriter, r *http.Request) {
	if !s.singleAdminEditing() {
		http.Error(w, "изменение прав недоступно", http.StatusForbidden)
		return
	}
	var req struct {
		Shares []Share `json:"shares"`
	}
	if err := decode(r, &req); err != nil || len(req.Shares) == 0 || len(req.Shares) > 32 {
		answer(w, nil, errors.New("выберите от 1 до 32 ресурсов"))
		return
	}
	err := s.m.changePublication(func(doc document) ([]byte, error) {
		known, err := s.m.users()
		if err != nil {
			return nil, err
		}
		var raw []byte
		seen := map[string]bool{}
		for _, share := range req.Shares {
			key := strings.ToLower(share.Name)
			if seen[key] {
				return nil, errors.New("ресурс указан дважды")
			}
			seen[key] = true
			section, ok := doc.section(share.Name)
			if !ok {
				return nil, errors.New("ресурс не найден")
			}
			values := doc.settings(section)
			if values["read list"] != "" || values["invalid users"] != "" || values["force user"] != "" {
				return nil, errors.New("у ресурса есть дополнительные правила доступа")
			}
			raw, err = doc.edit(share, false, known, s.m.resolve)
			if err != nil {
				return nil, err
			}
			doc, err = parse(raw)
			if err != nil {
				return nil, err
			}
		}
		return raw, nil
	})
	if err == nil {
		s.actionEvent("Изменены права доступа · ресурсов: %d", len(req.Shares))
	}
	answer(w, map[string]bool{"ok": true}, err)
}

func (s *Server) logs(w http.ResponseWriter, _ *http.Request) {
	result := map[string]string{"panel": s.journal.text()}
	if s.m.preview {
		result["status"] = "На локальной копии доступен журнал панели."
		answer(w, result, nil)
		return
	}
	dir := filepath.Join(routerRun, "log")
	items, err := os.ReadDir(dir)
	if err != nil {
		result["status"] = "Каталог журнала SMB недоступен."
		answer(w, result, nil)
		return
	}
	sort.Slice(items, func(i, j int) bool {
		a, ae := items[i].Info()
		b, be := items[j].Info()
		return ae == nil && (be != nil || a.ModTime().After(b.ModTime()))
	})
	var log strings.Builder
	for _, entry := range items {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "log.") {
			continue
		}
		if value, err := readTail(filepath.Join(dir, entry.Name()), 4096); err == nil {
			fmt.Fprintf(&log, "%s\n%s\n", entry.Name(), value)
		}
		if log.Len() > 8192 {
			break
		}
	}
	result["log"] = publicLog(log.String())
	answer(w, result, nil)
}

type authResult struct {
	http.ResponseWriter
	code int
}

func (w *authResult) WriteHeader(code int) { w.code = code; w.ResponseWriter.WriteHeader(code) }
