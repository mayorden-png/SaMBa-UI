// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"golang.org/x/crypto/pbkdf2"
)

const sessionCookie = "__Host-homeserver"

var domainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

func validDomainName(name string) bool { return len(name) <= 253 && domainPattern.MatchString(name) }

type credential struct {
	Salt []byte
	Hash []byte
}

type webSession struct {
	user    string
	expires time.Time
}

type loginBudget struct {
	until    time.Time
	attempts int
}

type webAuth struct {
	credentials map[string]credential
	file        string
	clients     map[netip.Addr]bool
	sessions    map[[32]byte]webSession
	budgets     map[netip.Addr]loginBudget
	workers     chan struct{}
	lock        sync.Mutex
	singleAdmin bool
}

func derivePassword(password string, salt []byte) ([]byte, error) {
	return pbkdf2.Key([]byte(password), salt, 600000, 32, sha256.New), nil
}

// InitWebAccounts accepts credentials through a caller-controlled private input stream.
func InitWebAccounts(file string, passwords map[string]string) error {
	records := make(map[string]credential, 2)
	if len(passwords) < 1 || len(passwords) > 16 {
		return errors.New("укажите от 1 до 16 учётных записей")
	}
	for user, password := range passwords {
		if !safeName.MatchString(user) {
			return errors.New("некорректное имя")
		}
		if len(password) < 14 || len(password) > 256 {
			return errors.New("длина каждого пароля должна быть от 14 до 256 байт")
		}
		salt := make([]byte, 32)
		if _, err := rand.Read(salt); err != nil {
			return err
		}
		hash, err := derivePassword(password, salt)
		if err != nil {
			return err
		}
		records[user] = credential{Salt: salt, Hash: hash}
	}
	return createCredentials(file, records)
}

func InitAdminAccount(file, user, password string) error {
	if !safeName.MatchString(user) || len(password) < 14 || len(password) > 256 {
		return errors.New("нужно допустимое имя администратора и пароль от 14 до 256 байт")
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	hash, err := derivePassword(password, salt)
	if err != nil {
		return err
	}
	return createCredentials(file, map[string]credential{user: {Salt: salt, Hash: hash}})
}

func createCredentials(file string, records map[string]credential) error {
	raw, err := json.Marshal(records)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := writeFile(f, raw); err != nil {
		_ = os.Remove(file)
		return err
	}
	return nil
}

func panelClients(host string, allowed []string) (map[netip.Addr]bool, error) {
	address, _, err := net.SplitHostPort(host)
	if err != nil || address != "127.0.0.1" {
		return nil, errors.New("основной сокет должен быть локальным")
	}
	if len(allowed) == 0 || len(allowed) > 16 {
		return nil, errors.New("укажите от одного до 16 точных IPv4-адресов клиентов")
	}
	clients := make(map[netip.Addr]bool)
	for _, value := range allowed {
		ip, err := netip.ParseAddr(value)
		if err != nil || !ip.Is4() || !ip.IsLoopback() {
			return nil, errors.New("адрес клиента не входит в разрешённую область")
		}
		clients[ip] = true
	}
	return clients, nil
}

func NewCertificateViewer(m *Manager, host string, allowed []string) (*Server, error) {
	clients, err := panelClients(host, allowed)
	if err != nil {
		return nil, err
	}
	return &Server{m: m, host: host, certClients: clients}, nil
}

// NewPrivateHTTPViewer exposes read-only pages only to the approved LAN and
// WireGuard source addresses. The legacy SSH-tunneled panel is independent.
func NewPrivateHTTPViewer(m *Manager, host string, allowed []string) (*Server, error) {
	address, _, err := net.SplitHostPort(host)
	if err != nil || address != "127.0.0.1" {
		return nil, errors.New("HTTP-просмотр доступен только на 127.0.0.1")
	}
	clients := make(map[netip.Addr]bool)
	for _, entry := range allowed {
		switch entry {
		case "127.0.0.1":
			clients[netip.MustParseAddr(entry)] = true
		default:
			return nil, errors.New("адрес не разрешён для HTTP-просмотра")
		}
	}
	if len(clients) == 0 {
		return nil, errors.New("не заданы источники HTTP-просмотра")
	}
	return &Server{m: m, host: host, httpClients: clients}, nil
}

func NewTLSServer(m *Manager, host, file string, allowed []string) (*Server, error) {
	return newTLSAccountServer(m, host, file, allowed, false)
}

func NewTLSAdminServer(m *Manager, host, file string, allowed []string) (*Server, error) {
	if !m.preview {
		address, _, err := net.SplitHostPort(host)
		if err != nil || address != "127.0.0.1" {
			return nil, errors.New("пилот роутер доступен только через локальный SSH-туннель")
		}
	}
	panel, err := newTLSAccountServer(m, host, file, allowed, true)
	if err != nil {
		return nil, err
	}
	if m.preview {
		if err := m.openLabAccounts(); err != nil {
			return nil, err
		}
	}
	return panel, nil
}

func newTLSAccountServer(m *Manager, host, file string, allowed []string, single bool) (*Server, error) {
	clients, err := panelClients(host, allowed)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("нужен закрытый файл учётных записей")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var records map[string]credential
	if json.Unmarshal(raw, &records) != nil || len(records) == 0 || len(records) > 16 || single && len(records) != 1 {
		return nil, errors.New("файл учётных записей повреждён")
	}
	for user, c := range records {
		if !safeName.MatchString(user) || len(c.Salt) != 32 || len(c.Hash) != 32 {
			return nil, errors.New("файл учётных записей повреждён")
		}
	}
	return &Server{m: m, host: host, writes: m.preview, web: &webAuth{
		credentials: records, file: file, clients: clients, sessions: make(map[[32]byte]webSession),
		budgets: make(map[netip.Addr]loginBudget), workers: make(chan struct{}, 2), singleAdmin: single,
	}}, nil
}

func (a *webAuth) active(r *http.Request) bool {
	return a.sessionUser(r) != ""
}

func (a *webAuth) sessionUser(r *http.Request) string {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || len(cookie.Value) != 64 {
		return ""
	}
	token := sha256.Sum256([]byte(cookie.Value))
	a.lock.Lock()
	defer a.lock.Unlock()
	session, ok := a.sessions[token]
	if ok && time.Now().Before(session.expires) {
		return session.user
	}
	return ""
}

func (a *webAuth) login(w http.ResponseWriter, r *http.Request, ip netip.Addr) {
	var request struct {
		User     string
		Password string
		Remember bool
	}
	if decode(r, &request) != nil || len(request.Password) > 256 || len(request.User) > 32 {
		http.Error(w, "некорректный запрос", http.StatusBadRequest)
		return
	}
	select {
	case a.workers <- struct{}{}:
		defer func() { <-a.workers }()
	default:
		http.Error(w, "повторите позже", http.StatusTooManyRequests)
		return
	}
	now := time.Now()
	a.lock.Lock()
	budget := a.budgets[ip]
	if !now.Before(budget.until) {
		budget = loginBudget{until: now.Add(time.Minute)}
	}
	if budget.attempts >= 5 {
		a.lock.Unlock()
		w.Header().Set("Retry-After", "60")
		http.Error(w, "слишком много попыток", http.StatusTooManyRequests)
		return
	}
	budget.attempts++
	a.budgets[ip] = budget
	record, known := a.credentials[request.User]
	if !known {
		for _, record = range a.credentials {
			break
		}
	}
	a.lock.Unlock()
	candidate, err := derivePassword(request.Password, record.Salt)
	if err != nil || subtle.ConstantTimeCompare(candidate, record.Hash) != 1 || !known {
		http.Error(w, "неверные данные для входа", http.StatusUnauthorized)
		return
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		http.Error(w, "ошибка создания сеанса", http.StatusInternalServerError)
		return
	}
	value := hex.EncodeToString(secret)
	a.lock.Lock()
	cookie, cookieErr := r.Cookie(sessionCookie)
	if cookieErr == nil {
		delete(a.sessions, sha256.Sum256([]byte(cookie.Value)))
	}
	for key, session := range a.sessions {
		if !now.Before(session.expires) {
			delete(a.sessions, key)
		}
	}
	if len(a.sessions) >= 64 {
		a.lock.Unlock()
		http.Error(w, "слишком много активных сеансов", http.StatusTooManyRequests)
		return
	}
	if saved := a.credentials[request.User]; !known || subtle.ConstantTimeCompare(saved.Hash, record.Hash) != 1 {
		a.lock.Unlock()
		http.Error(w, "повторите вход", http.StatusUnauthorized)
		return
	}
	cookie = &http.Cookie{Name: sessionCookie, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	expires := now.Add(8 * time.Hour)
	if request.Remember && a.singleAdmin {
		expires = now.Add(30 * 24 * time.Hour)
		cookie.MaxAge = 30 * 24 * 60 * 60
		cookie.Expires = expires.UTC()
	}
	a.sessions[sha256.Sum256([]byte(value))] = webSession{user: request.User, expires: expires}
	a.lock.Unlock()
	http.SetCookie(w, cookie)
	answer(w, map[string]string{"user": request.User}, nil)
}

func (a *webAuth) changePassword(w http.ResponseWriter, r *http.Request, ip netip.Addr) {
	var req struct{ Current, Password, Confirm, User string }
	if decode(r, &req) != nil || len(req.Current) > 256 || len(req.Password) < 14 || len(req.Password) > 256 ||
		(a.singleAdmin && (req.Confirm != req.Password || req.User != "" && !safeName.MatchString(req.User))) ||
		(!a.singleAdmin && (req.Current == req.Password || req.User != "")) {
		http.Error(w, "укажите текущий и новый пароль длиной от 14 до 256 байт", http.StatusBadRequest)
		return
	}
	select {
	case a.workers <- struct{}{}:
		defer func() { <-a.workers }()
	default:
		http.Error(w, "повторите позже", http.StatusTooManyRequests)
		return
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		http.Error(w, "требуется вход", http.StatusUnauthorized)
		return
	}
	token := sha256.Sum256([]byte(cookie.Value))
	now := time.Now()
	a.lock.Lock()
	session, ok := a.sessions[token]
	if !ok || !now.Before(session.expires) {
		a.lock.Unlock()
		http.Error(w, "требуется вход", http.StatusUnauthorized)
		return
	}
	budget := a.budgets[ip]
	if !now.Before(budget.until) {
		budget = loginBudget{until: now.Add(time.Minute)}
	}
	if budget.attempts >= 5 {
		a.lock.Unlock()
		w.Header().Set("Retry-After", "60")
		http.Error(w, "слишком много попыток", http.StatusTooManyRequests)
		return
	}
	budget.attempts++
	a.budgets[ip] = budget
	record := a.credentials[session.user]
	a.lock.Unlock()
	current, err := derivePassword(req.Current, record.Salt)
	if err != nil || subtle.ConstantTimeCompare(current, record.Hash) != 1 {
		http.Error(w, "текущий пароль не принят", http.StatusUnauthorized)
		return
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		http.Error(w, "не удалось обновить пароль", http.StatusInternalServerError)
		return
	}
	hash, err := derivePassword(req.Password, salt)
	if err != nil {
		http.Error(w, "не удалось обновить пароль", http.StatusInternalServerError)
		return
	}
	a.lock.Lock()
	defer a.lock.Unlock()
	if _, ok := a.sessions[token]; !ok || subtle.ConstantTimeCompare(a.credentials[session.user].Hash, record.Hash) != 1 {
		http.Error(w, "повторите вход", http.StatusUnauthorized)
		return
	}
	next := maps.Clone(a.credentials)
	target := session.user
	if a.singleAdmin && req.User != "" {
		target = req.User
	}
	delete(next, session.user)
	next[target] = credential{Salt: salt, Hash: hash}
	if err := replaceCredentials(a.file, next); err != nil {
		http.Error(w, "не удалось сохранить пароль", http.StatusInternalServerError)
		return
	}
	a.credentials = next
	for key, active := range a.sessions {
		if active.user == session.user {
			delete(a.sessions, key)
		}
	}
	delete(a.budgets, ip)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	answer(w, map[string]bool{"ok": true}, nil)
}

func replaceCredentials[T any](path string, records T) error {
	raw, err := json.Marshal(records)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".homeserver-accounts-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err := writeFile(temp, raw); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func (a *webAuth) logout(w http.ResponseWriter, r *http.Request) {
	if token, err := r.Cookie(sessionCookie); err == nil {
		a.lock.Lock()
		delete(a.sessions, sha256.Sum256([]byte(token.Value)))
		a.lock.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	answer(w, map[string]bool{"ok": true}, nil)
}
