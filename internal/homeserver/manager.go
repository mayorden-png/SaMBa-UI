// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var routerConf, routerRun, media, routerData string

const (
	mediaRecoveryName = "media-rights.pending.json"
)

// Manager never owns the Samba service lifecycle.
type Manager struct {
	restartArgs []string
	guarded     bool // Once a checked encrypted copy exists, do not emit a second clear copy.
	mu          sync.Mutex
	preview     bool
	conf        string
	root        string
	data        string
	labAccounts map[string]labAccount
}

func NewManager(previewDir string, router bool) (*Manager, error) {
	var m *Manager
	if router && previewDir == "" && runtime.GOOS == "linux" {
		if !profileOK {
			return nil, errors.New("для работы нужен проверенный профиль установки")
		}
		m = &Manager{conf: routerConf, root: media, data: routerData}
		if _, err := m.master(); err != nil {
			return nil, err
		}
		if p, err := filepath.EvalSymlinks(media); err != nil || p != media {
			return nil, errors.New("том MEDIA недоступен по ожидаемому пути")
		}
		if err := m.recoverMediaRights(); err != nil {
			return nil, fmt.Errorf("восстановление прав MEDIA: %w", err)
		}
		if _, err := command("testparm", "-s", routerConf); err != nil {
			return nil, errors.New("проверка рабочего smb.conf завершилась ошибкой")
		}
	} else if !router && previewDir != "" {
		root, err := filepath.Abs(previewDir)
		if err != nil {
			return nil, err
		}
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			return nil, err
		}
		m = &Manager{preview: true, conf: filepath.Join(real, "smb.conf"),
			root: filepath.Join(real, "MEDIA"), data: filepath.Join(real, "panel")}
	} else {
		return nil, errors.New("укажите ровно один режим — лаборатория или роутер")
	}
	if _, err := m.snapshot(); err != nil {
		return nil, err
	}
	if !m.preview {
		if err := m.checkLayout(); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (m *Manager) snapshot() ([]byte, error) {
	info, err := os.Lstat(m.conf)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("smb.conf должен быть обычным файлом")
	}
	if info.Size() > 1<<20 {
		return nil, errors.New("smb.conf слишком велик")
	}
	return os.ReadFile(m.conf)
}

func (m *Manager) resolve(path string) (string, error) {
	if strings.ContainsAny(path, "\r\n\t\x00%#;") || !filepath.IsAbs(path) {
		return "", errors.New("укажите абсолютный путь внутри MEDIA")
	}
	path = filepath.Clean(path)
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !inside(m.root, path) || real != path {
		return "", errors.New("допустим только существующий каталог внутри MEDIA без символических ссылок")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", errors.New("путь должен указывать на каталог")
	}
	if !m.preview {
		mounts, err := os.ReadFile("/proc/mounts")
		if err != nil {
			return "", errors.New("том MEDIA не смонтирован")
		}
		found := false
		escapes := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")
		for _, line := range strings.Split(string(mounts), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			mount := escapes.Replace(fields[1])
			if mount == m.root {
				found = true
			} else if inside(m.root, mount) && (mount == path || inside(mount, path) || inside(path, mount)) {
				return "", errors.New("ресурс пересекает вложенный том")
			}
		}
		if !found {
			return "", errors.New("том MEDIA не смонтирован")
		}
	}
	return path, nil
}

func (m *Manager) checkLayout() error {
	if m.preview {
		return nil
	}
	raw, err := m.snapshot()
	if err != nil {
		return err
	}
	d, err := parse(raw)
	if err != nil {
		return err
	}
	global, ok := d.section("global")
	if !ok {
		return errors.New("отсутствует секция global")
	}
	v := d.settings(global)
	if v["interfaces"] != serverInterfaces || v["bind interfaces only"] != "yes" ||
		v["hosts allow"] != Networks || v["passdb backend"] != "tdbsam:"+routerRun+"/private/passdb.tdb" ||
		v["private dir"] != routerRun+"/private" || v["pid directory"] != routerRun+"/run" {
		return errors.New("изменилась привязка сервера SMB или путь к базе пользователей")
	}
	return nil
}

func (m *Manager) users() (map[string]bool, error) {
	if m.preview {
		if m.labAccounts != nil {
			out := make(map[string]bool, len(m.labAccounts))
			for name := range m.labAccounts {
				out[name] = true
			}
			return out, nil
		}
		return map[string]bool{"admin": true, "media": true, "sambatest": true}, nil
	}
	if _, err := m.master(); err != nil {
		return nil, err
	}
	if err := m.checkLayout(); err != nil {
		return nil, err
	}
	output, err := command("pdbedit", "-s", m.conf, "-L")
	if err != nil {
		return nil, errors.New("база Samba недоступна")
	}
	out := map[string]bool{}
	for _, row := range strings.Split(string(output), "\n") {
		name, _, ok := strings.Cut(row, ":")
		if ok && safeName.MatchString(name) {
			out[name] = true
		}
	}
	return out, nil
}

func (m *Manager) account(action, user, password string, provision bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkRightsReady(); err != nil {
		return err
	}
	if !safeName.MatchString(user) || user == "root" {
		return errors.New("недопустимое имя пользователя")
	}
	known, err := m.users()
	if err != nil {
		return err
	}
	flags := []string{"-c", m.conf, "-s"}
	switch action {
	case "enroll":
		if err := m.ensureAccountNameAvailable(user); err != nil {
			return err
		}
		for existing := range known {
			if strings.EqualFold(existing, user) {
				return errors.New("учётная запись SMB уже существует")
			}
		}
		if !provision && !m.preview && !localServiceAccount(user) {
			return errors.New("нужна отдельная существующая учётная запись Entware без оболочки")
		}
		flags = append(flags, "-a")
	case "password":
		if !known[user] {
			return errors.New("учётная запись Samba отсутствует")
		}
	case "disable", "enable":
		if !known[user] || password != "" {
			return errors.New("некорректная операция с учётной записью")
		}
		flag := "-e"
		if action == "disable" {
			flag = "-d"
		}
		flags = append(flags, flag)
	case "delete":
		if !provision || m.preview || password != "" || protectedSambaUser(user) {
			return errors.New("удаление учётной записи недоступно")
		}
		return m.deleteSMBAccount(user)
	default:
		return errors.New("неизвестная операция")
	}
	flags = append(flags, user)
	if action == "password" || action == "enroll" {
		if len(password) < 12 || len(password) > 256 || strings.ContainsAny(password, "\r\n\x00") {
			return errors.New("пароль должен содержать от 12 до 256 байт без перевода строки")
		}
	}
	if m.preview {
		return errors.New("операции с паролями доступны только после отдельного запуска на роутер")
	}
	c, stop, err := fixedCommand("smbpasswd", flags...)
	if err != nil {
		return err
	}
	defer stop()
	if password != "" {
		c.Stdin = strings.NewReader(password + "\n" + password + "\n")
	}
	var undo func() error
	if action == "enroll" && provision {
		if err := m.checkNewAccountAccess(user); err != nil {
			return err
		}
		if !localServiceAccount(user) {
			undo, err = provisionSMBIdentity("/opt/etc", "/etc", user)
			if err != nil {
				return err
			}
		}
	}
	if err := c.Run(); err != nil {
		if undo != nil {
			current, checkErr := m.users()
			if checkErr != nil || current[user] || undo() != nil {
				return errors.New("Samba отклонила операцию. Состояние новой локальной записи нужно проверить")
			}
		}
		return errors.New("Samba отклонила операцию с пользователем")
	}
	return nil
}

func localServiceAccount(name string) bool {
	data, err := os.ReadFile("/opt/etc/passwd")
	if err != nil {
		return false
	}
	for _, row := range strings.Split(string(data), "\n") {
		parts := strings.Split(row, ":")
		if len(parts) != 7 || parts[0] != name {
			continue
		}
		uid, err := strconv.Atoi(parts[2])
		return err == nil && uid >= 1000 && (filepath.Base(parts[6]) == "false" || filepath.Base(parts[6]) == "nologin")
	}
	return false
}

func (m *Manager) backup(raw []byte) (string, error) {
	dir := filepath.Join(m.data, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return "", errors.New("путь к резервным копиям содержит символическую ссылку")
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm()&0077 != 0 && !m.preview {
		return "", errors.New("каталог резервных копий доступен посторонним")
	}
	f, err := os.CreateTemp(dir, time.Now().UTC().Format("20060102T150405Z")+"-smb.conf-*")
	if err != nil {
		return "", err
	}
	if err := writeFile(f, raw); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return filepath.Base(f.Name()), nil
}

func writeFile(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (m *Manager) changeShare(share Share, create bool) error {
	return m.changePublication(func(doc document) ([]byte, error) {
		known, err := m.users()
		if err != nil {
			return nil, err
		}
		return doc.edit(share, create, known, m.resolve)
	})
}

func (m *Manager) changePublication(edit func(document) ([]byte, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changePublicationLocked(edit)
}

func (m *Manager) changePublicationLocked(edit func(document) ([]byte, error)) error {
	old, err := m.snapshot()
	if err != nil {
		return err
	}
	doc, err := parse(old)
	if err != nil {
		return err
	}
	next, err := edit(doc)
	if err != nil || bytes.Equal(old, next) {
		return err
	}
	return m.commitPublicationLocked(old, next)
}

func (m *Manager) commitPublicationLocked(old, next []byte) error {
	return m.commitPublicationWithGroupsLocked(old, next, false)
}

func (m *Manager) SyncMediaGroups() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.preview {
		return errors.New("настройка групп записи доступна только на роутер")
	}
	raw, err := m.snapshot()
	if err != nil {
		return err
	}
	return m.commitPublicationWithGroupsLocked(raw, raw, true)
}

func (m *Manager) commitPublicationWithGroupsLocked(old, next []byte, forceGroups bool) (err error) {

	useGroups := false
	if !m.preview {
		if err := m.checkRightsReady(); err != nil {
			return err
		}
		if _, err := m.master(); err != nil {
			return err
		}
		groups, err := explicitMediaGroups(old)
		if err != nil {
			return err
		}
		useGroups = forceGroups || len(groups) != 0
		if useGroups {
			next, _, err = mediaGroupConfig(next, m.root)
			if err != nil {
				return err
			}
		}
	}
	dir := filepath.Dir(m.conf)
	f, err := os.CreateTemp(dir, ".homeserver-smb-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := writeFile(f, next); err != nil {
		return err
	}
	if !m.preview {
		if _, err := command("testparm", "-s", f.Name()); err != nil {
			return errors.New("testparm отклонил конфигурацию")
		}
	}
	latest, err := m.snapshot()
	if err != nil || !bytes.Equal(old, latest) {
		return errors.New("smb.conf изменён другим процессом")
	}
	if !m.guarded {
		if _, err := m.backup(old); err != nil {
			return errors.New("не удалось сохранить резервную копию smb.conf")
		}
	}
	keepGroups := false
	if useGroups {
		finish, err := m.applyMediaGroups(old, next)
		if err != nil {
			return err
		}
		defer func() {
			if rollbackErr := finish(keepGroups); rollbackErr != nil {
				err = errors.Join(err, errors.New("откат групп записи не подтверждён"), rollbackErr)
			}
		}()
	}
	if bytes.Equal(old, next) {
		keepGroups = true
		return nil
	}
	if err := os.Rename(f.Name(), m.conf); err != nil {
		return err
	}
	if !m.preview {
		if err := syncDirectory(dir); err != nil {
			return err
		}
	}
	if m.preview || m.reload() == nil {
		keepGroups = true
		return nil
	}
	restore, err := os.CreateTemp(dir, ".homeserver-restore-*")
	if err == nil {
		defer os.Remove(restore.Name())
		err = writeFile(restore, old)
	}
	if err == nil {
		err = os.Rename(restore.Name(), m.conf)
	}
	if err == nil {
		err = m.reload()
	}
	if err != nil {
		return errors.New("применение и автоматический откат не подтверждены — используйте резервную копию")
	}
	return errors.New("применение не подтверждено, исходная конфигурация возвращена")
}

func (m *Manager) checkRightsReady() error {
	if m.preview {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(m.data, "backups", mediaRecoveryName)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("сначала завершите восстановление прав MEDIA")
	}
	return nil
}

func fixedCommand(name string, args ...string) (*exec.Cmd, context.CancelFunc, error) {
	switch name {
	case "testparm", "pdbedit", "smbpasswd", "smbcontrol", "smbstatus":
	default:
		return nil, nil, errors.New("неподдерживаемая операция")
	}
	for _, dir := range []string{"/opt/bin", "/opt/sbin"} {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
			c := exec.CommandContext(ctx, path, args...)
			c.Env = []string{"PATH=/opt/sbin:/opt/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
			return c, stop, nil
		}
	}
	return nil, nil, fmt.Errorf("не найдена утилита %s", name)
}

func command(name string, args ...string) ([]byte, error) {
	c, stop, err := fixedCommand(name, args...)
	if err != nil {
		return nil, err
	}
	defer stop()
	return c.Output()
}

func (m *Manager) master() (int, error) {
	data, err := os.ReadFile(filepath.Join(routerRun, "run", "smbd.pid"))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 || !sambaProcess(pid) {
		return 0, errors.New("не удалось подтвердить процесс smbd")
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return 0, err
	}
	args := strings.Split(string(raw), "\x00")
	for i := 1; i < len(args)-1; i++ {
		if (args[i] == "-s" || args[i] == "--configfile") && args[i+1] == routerConf ||
			args[i] == "--configfile="+routerConf {
			return pid, nil
		}
	}
	return 0, errors.New("smbd запущен с другим конфигурационным файлом")
}

func sambaProcess(pid int) bool {
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	expected, known := filepath.EvalSymlinks("/opt/sbin/smbd")
	return err == nil && known == nil && exe == expected
}

func sambaTree(master int) []int {
	pids := []int{master}
	entries, _ := os.ReadDir("/proc")
	children := map[int][]int{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || !sambaProcess(pid) {
			continue
		}
		body, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
		if err != nil {
			continue
		}
		for _, row := range strings.Split(string(body), "\n") {
			if p, ok := strings.CutPrefix(row, "PPid:"); ok {
				parent, _ := strconv.Atoi(strings.TrimSpace(p))
				children[parent] = append(children[parent], pid)
				break
			}
		}
	}
	for i := 0; i < len(pids); i++ {
		pids = append(pids, children[pids[i]]...)
	}
	return pids
}

func (m *Manager) reload() error {
	pid, err := m.master()
	if err != nil {
		return err
	}
	for _, target := range sambaTree(pid) {
		if !sambaProcess(target) {
			continue
		}
		if _, err := command("smbcontrol", "-s", m.conf, strconv.Itoa(target), "reload-config"); err != nil {
			if !sambaProcess(target) {
				continue
			}
			process, err := os.FindProcess(target)
			if err != nil {
				return err
			}
			// SIGHUP reloads only the already verified Samba process on Linux.
			if err := process.Signal(syscall.Signal(1)); err != nil && sambaProcess(target) {
				return err
			}
		}
	}
	current, err := m.master()
	if err != nil || current != pid {
		return errors.New("сохранившийся экземпляр smbd не подтверждён")
	}
	return nil
}

func readTail(path string, limit int64) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("журнал недоступен")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info.Size() > limit {
		if _, err := f.Seek(info.Size()-limit, io.SeekStart); err != nil {
			return "", err
		}
	}
	value, err := io.ReadAll(io.LimitReader(f, limit))
	return string(value), err
}
