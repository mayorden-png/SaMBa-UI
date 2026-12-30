//go:build linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func reserve230(path string, need uint64) error {
	var st syscall.Statfs_t
	if e := syscall.Statfs(path, &st); e != nil || uint64(st.Bavail)*uint64(st.Bsize) < need {
		return errors.New("недостаточно места для двух сборок и страховки")
	}
	return nil
}
func copyVerified(src, dst string, info releaseItem, mode os.FileMode) error {
	fd, e := os.Open(src)
	if e != nil {
		return e
	}
	defer fd.Close()
	out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if e != nil {
		return e
	}
	n, e := io.Copy(out, io.LimitReader(fd, info.Size+1))
	if e == nil {
		e = out.Sync()
	}
	ce := out.Close()
	actual, ae := describeFile(dst, maxPanel)
	if e != nil || ae != nil || ce != nil || actual != info || n != info.Size {
		return errors.New("проверка записи не пройдена")
	}
	return nil
}
func buildStage(base, dir, from string, reinstall bool) error {
	if exists(filepath.Join(base, "pending")) {
		return errors.New("предыдущая операция не закончена")
	}
	c, e := loadPrivate(dir)
	if e != nil {
		return e
	}
	key := readLabel(filepath.Join(dir, "release.pub"))
	meta, e := checkFolder(from, key)
	if e != nil {
		return e
	}
	if !reinstall && !versionAfter(meta.Version, Version()) {
		return errors.New("ожидается более новая версия")
	}
	if e = reserve230(base, uint64(meta.Assets[nativePanel()].Size+meta.Assets["source.zip"].Size)+48<<20); e != nil {
		return e
	}
	root := filepath.Join(base, "active")
	var previous string
	if exists(filepath.Join(root, "panel")) {
		prev, e := checkFolder(root, key)
		if e != nil {
			return errors.New("контроль установленной версии не пройден")
		}
		previous = prev.Version
		if versionAfter(previous, meta.Version) {
			return errors.New("понижение только при явном откате")
		}
	} else if _, err := os.Lstat(root); !os.IsNotExist(err) {
		return errors.New("занят путь активной версии")
	}
	if c.Data != dir {
		return errors.New("путь состояния")
	}
	stage, e := os.MkdirTemp(base, ".verified-")
	if e != nil {
		return e
	}
	prepared := false
	defer func() {
		if !prepared {
			os.RemoveAll(stage)
		}
	}()
	for _, name := range []string{nativePanel(), "source.zip", "release.json", "release.sig"} {
		target := name
		mode := os.FileMode(0600)
		if name == nativePanel() {
			target = "panel"
			mode = 0700
		}
		path := filepath.Join(from, name)
		details, e := describeFile(path, maxPanel)
		if e != nil {
			return e
		}
		if e = copyVerified(path, filepath.Join(stage, target), details, mode); e != nil {
			return e
		}
	}
	if _, e = checkFolder(stage, key); e != nil {
		return fmt.Errorf("проверка слота: %w", e)
	}
	if e = syncServiceDir(stage); e != nil {
		return e
	}
	plan := switchInfo{Stage: filepath.Base(stage), From: previous, To: meta.Version}
	data, e := json.Marshal(plan)
	if e != nil {
		return e
	}
	if e = atomicPrivate(filepath.Join(base, "pending"), data); e != nil {
		return e
	}
	prepared = true
	return nil
}

type switchInfo struct{ Stage, From, To string }

func readSwitch(base string) (switchInfo, error) {
	var plan switchInfo
	data, e := os.ReadFile(filepath.Join(base, "pending"))
	if e != nil {
		return plan, e
	}
	if json.Unmarshal(data, &plan) != nil || !strings.HasPrefix(plan.Stage, ".verified-") || filepath.Base(plan.Stage) != plan.Stage || !stableVersion(plan.To) || (plan.From != "" && !stableVersion(plan.From)) {
		return plan, errors.New("невалидная транзакция: " + plan.Stage + " " + plan.From + " " + plan.To)
	}
	return plan, nil
}
func pendingRecovery(base string) error {
	plan, e := readSwitch(base)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	active := filepath.Join(base, "active")
	prev := filepath.Join(base, "previous")
	stage := filepath.Join(base, plan.Stage)
	if !exists(filepath.Join(stage, "panel")) && exists(filepath.Join(active, "panel")) {
		if plan.From != "" && !exists(filepath.Join(prev, "panel")) {
			return errors.New("нет прежней сборки")
		}
		if e = os.Rename(active, stage); e != nil {
			return e
		}
	}
	if plan.From != "" && !exists(filepath.Join(active, "panel")) {
		if e = os.Rename(prev, active); e != nil {
			return e
		}
	}
	if e = syncServiceDir(base); e != nil {
		return e
	}
	if e = os.Remove(filepath.Join(base, "pending")); e != nil {
		return e
	}
	discardSlot(stage)
	return syncServiceDir(base)
}
func discardSlot(path string) {
	if st, e := os.Lstat(path); e == nil && st.IsDir() {
		for _, file := range []string{"panel", "source.zip", "release.json", "release.sig"} {
			_ = os.Remove(filepath.Join(path, file))
		}
		_ = os.Remove(path)
	}
}
func promote(base, state string) error {
	plan, e := readSwitch(base)
	if e != nil {
		return e
	}
	active := filepath.Join(base, "active")
	prev := filepath.Join(base, "previous")
	stage := filepath.Join(base, plan.Stage)
	meta, e := checkFolder(stage, readLabel(filepath.Join(state, "release.pub")))
	if e != nil {
		return e
	}
	if meta.Version != plan.To {
		return errors.New("метаданные слота")
	}
	if plan.From != "" {
		discardSlot(prev)
		if e = os.Rename(active, prev); e != nil {
			return e
		}
		if e = syncServiceDir(base); e != nil {
			return e
		}
	}
	if e = os.Rename(stage, active); e != nil {
		return e
	}
	return syncServiceDir(base)
}
func health(c Profile, dir, version string) error {
	data, e := os.ReadFile(filepath.Join(dir, "ssh.pem"))
	if e != nil {
		return e
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(data) {
		return errors.New("локальный TLS")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	url := "https://127.0.0.1:" + strconv.Itoa(c.Port)
	for _, path := range []string{"/dashboard/", "/api/dashboard", "/api/session", "/source.zip"} {
		res, e := client.Get(url + path)
		if e != nil {
			return e
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return fmt.Errorf("%s: HTTP %d", path, res.StatusCode)
		}
		if path == "/source.zip" {
			res.Body.Close()
			continue
		}
		raw, e := io.ReadAll(io.LimitReader(res.Body, 3<<20))
		res.Body.Close()
		if e != nil {
			return e
		}
		if version != "" && path == "/dashboard/" && !strings.Contains(string(raw), ">"+version+"</span>") {
			return errors.New("не совпала версия интерфейса")
		}
		if path == "/api/dashboard" {
			var d struct {
				Status   struct{ Running bool } `json:"status"`
				Shares   []json.RawMessage
				ReadOnly bool `json:"read_only"`
			}
			if json.Unmarshal(raw, &d) != nil || !d.ReadOnly || !d.Status.Running && !exists(filepath.Join(dir, "lab")) {
				return errors.New("проверка состояния SMB не пройдена")
			}
		}
	}
	return nil
}
func fileLock(name string) (*os.File, error) {
	f, e := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("операция выполняется")
	}
	return f, nil
}
func workerPid(base string) (int, error) {
	id, e := strconv.Atoi(readLabel(filepath.Join(base, "supervisor.pid")))
	if e != nil || id <= 1 {
		return 0, os.ErrNotExist
	}
	actual, e := os.Readlink(fmt.Sprintf("/proc/%d/exe", id))
	if e != nil || actual != filepath.Join(base, "supervisor") {
		return 0, os.ErrNotExist
	}
	return id, nil
}
func runningChild(base string, c Profile, state string, lab bool) (*exec.Cmd, chan error, error) {
	root := filepath.Join(base, "active")
	mode := "-serve"
	if lab {
		mode = "-lab-serve"
	}
	child := exec.Command(filepath.Join(root, "panel"), mode, state, root)
	child.Stderr = os.Stderr
	child.Stdout = os.Stderr
	child.Stderr = os.Stderr
	child.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	exit := make(chan error, 1)
	if e := child.Start(); e != nil {
		return nil, nil, e
	}
	go func() { exit <- child.Wait() }()
	return child, exit, nil
}
func stopChild(child *exec.Cmd, exit <-chan error) {
	if child == nil {
		return
	}
	_ = child.Process.Signal(syscall.SIGTERM)
	select {
	case <-exit:
	case <-time.After(12 * time.Second):
		_ = child.Process.Kill()
		<-exit
	}
}
func liveChild(base, state string, c Profile, lab bool) (*exec.Cmd, chan error, error) {
	key := readLabel(filepath.Join(state, "release.pub"))
	rel, e := checkFolder(filepath.Join(base, "active"), key)
	if e != nil {
		return nil, nil, e
	}
	child, exit, e := runningChild(base, c, state, lab)
	if e != nil {
		return nil, nil, e
	}
	for i := 0; i < 35; i++ {
		select {
		case <-exit:
			return nil, nil, errors.New("процесс панели завершился")
		case <-time.After(500 * time.Millisecond):
		}
		if e = health(c, state, rel.Version); e == nil {
			return child, exit, nil
		}
	}
	stopChild(child, exit)
	return nil, nil, fmt.Errorf("не пройдена проверка запуска: %w", e)
}
func supervise(base, state string) error {
	lock, e := fileLock(filepath.Join(base, "service.lock"))
	if e != nil {
		return e
	}
	defer lock.Close()
	c, e := loadPrivate(state)
	if e != nil {
		return e
	}
	lab := exists(filepath.Join(state, "lab"))
	sig := make(chan os.Signal, 3)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(sig)
	pid := filepath.Join(base, "supervisor.pid")
	if e = atomicPrivate(pid, []byte(strconv.Itoa(os.Getpid()))); e != nil {
		return e
	}
	defer os.Remove(pid)
	events := &Server{}
	events.product.events.init(state)
	if exists(filepath.Join(base, "pending")) {
		if e = pendingRecovery(base); e != nil {
			return e
		}
		events.event("rollback", "warning", "Отменена прерванная установка", "При запуске найден незакрытый переход")
	}
	var child *exec.Cmd
	var exit chan error
	defer func() { stopChild(child, exit) }()
	for {
		if exists(filepath.Join(base, "pending")) {
			plan, e := readSwitch(base)
			if e != nil {
				return e
			}
			if child != nil {
				stopChild(child, exit)
				child = nil
			}
			e = promote(base, state)
			if e == nil {
				child, exit, e = liveChild(base, state, c, lab)
			}
			if e == nil {
				e = os.Remove(filepath.Join(base, "pending"))
				if e == nil {
					_ = syncServiceDir(base)
					events.product.events.init(state)
					events.event("install", "success", "Панель обновлена до "+plan.To, "Проверены HTTPS, статус, сеанс и исходники")
					continue
				}
			}
			if child != nil {
				stopChild(child, exit)
				child = nil
			}
			if err := pendingRecovery(base); err != nil {
				events.event("rollback", "error", "Требуется ручная проверка", "Не удалось вернуть предыдущий слот")
				return err
			}
			events.product.events.init(state)
			events.event("rollback", "success", "Возвращена предыдущая версия", "Установка не прошла проверку запуска")
			if plan.From == "" {
				return e
			}
		}
		if child == nil {
			child, exit, e = liveChild(base, state, c, lab)
			if e != nil {
				return e
			}
		}
		select {
		case <-exit:
			child = nil
			return errors.New("дочерний процесс остановлен")
		case signal := <-sig:
			if signal != syscall.SIGHUP {
				return nil
			}
			if !exists(filepath.Join(base, "pending")) {
				stopChild(child, exit)
				child = nil
			}
		}
	}
}
func service(base, state, mode string) error {
	c, e := loadPrivate(state)
	if e != nil {
		return e
	}
	pid, pe := workerPid(base)
	switch mode {
	case "status":
		if pe != nil {
			return pe
		}
		fmt.Println("Служба работает")
		return nil
	case "stop":
		if pe != nil {
			return nil
		}
		if e = syscall.Kill(pid, syscall.SIGTERM); e != nil {
			return e
		}
		for i := 0; i < 160; i++ {
			if _, e = workerPid(base); e != nil {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("процесс ещё не остановлен")
	case "restart":
		if e = service(base, state, "stop"); e != nil {
			return e
		}
		return service(base, state, "start")
	case "start":
		if pe == nil {
			return nil
		}
		proc := exec.Command(filepath.Join(base, "supervisor"), "-supervise", base, state)
		if exists(filepath.Join(state, "lab")) {
			proc.Stderr = os.Stderr
		}
		proc.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if e = proc.Start(); e != nil {
			return e
		}
		defer proc.Process.Release()
		for i := 0; i < 80; i++ {
			time.Sleep(400 * time.Millisecond)
			if _, e := workerPid(base); e == nil && !exists(filepath.Join(base, "pending")) && health(c, state, "") == nil {
				return nil
			}
		}
		return errors.New("панель не запустилась")
	}
	return errors.New("start, stop, restart, status")
}
func activate(base, state, from string) error {
	c, e := loadPrivate(state)
	if e != nil {
		return e
	}
	lock, e := fileLock(filepath.Join(base, "deploy.lock"))
	if e != nil {
		return e
	}
	defer lock.Close()
	rel, e := checkFolder(from, readLabel(filepath.Join(state, "release.pub")))
	if e != nil {
		return fmt.Errorf("контроль пакета для обновления: %w", e)
	}
	old := exists(filepath.Join(base, "active", "panel"))
	pid, pe := workerPid(base)
	if old && pe != nil {
		return errors.New("сначала запустите существующую панель")
	}
	if old {
		if e = standaloneGuard(base, state, c); e != nil {
			return e
		}
	}
	if e = buildStage(base, state, from, true); e != nil {
		return fmt.Errorf("подготовка: %w", e)
	}
	if !old {
		if e = promote(base, state); e != nil {
			_ = pendingRecovery(base)
			return e
		}
		if e = os.Remove(filepath.Join(base, "pending")); e != nil {
			return e
		}
		if e = service(base, state, "start"); e != nil {
			_ = service(base, state, "stop")
			discardSlot(filepath.Join(base, "active"))
			return e
		}
	} else {
		if e = syscall.Kill(pid, syscall.SIGHUP); e != nil {
			_ = pendingRecovery(base)
			return e
		}
		for i := 0; i < 95 && exists(filepath.Join(base, "pending")); i++ {
			time.Sleep(400 * time.Millisecond)
		}
	}
	r, e := checkFolder(filepath.Join(base, "active"), readLabel(filepath.Join(state, "release.pub")))
	if e != nil || r.Version != rel.Version || exists(filepath.Join(base, "pending")) || health(c, state, rel.Version) != nil {
		return errors.New("проверка активации не пройдена")
	}
	return nil
}
func standaloneGuard(base, state string, c Profile) error {
	v, e := checkFolder(filepath.Join(base, "active"), readLabel(filepath.Join(state, "release.pub")))
	if e != nil {
		return e
	}
	data, e := os.ReadFile(c.Config)
	if e != nil {
		return e
	}
	s := &Server{m: &Manager{data: state}}
	_, e = s.guardCopyLocked("reinstall-"+v.Version, data)
	return e
}
func managedCommand(args []string) (bool, error) {
	if len(args) == 3 && args[0] == "-validate-profile" {
		if err := LoadProfile(args[1], true); err != nil {
			return true, err
		}
		_, e := findMasterProfile()
		return true, e
	}
	if len(args) == 3 && args[0] == "-verify-dir" {
		rel, e := checkFolder(args[1], args[2])
		if e != nil {
			return true, e
		}
		if rel.Version != Version() {
			return true, errors.New("версия пакета отличается от программы")
		}
		return true, nil
	}
	if len(args) == 2 && args[0] == "-preflight" {
		c, e := loadPrivate(args[1])
		if e != nil {
			return true, e
		}
		if exists(filepath.Join(c.Data, "lab")) {
			return true, LoadProfile(filepath.Join(c.Data, "profile.json"), false)
		}
		if e = LoadProfile(filepath.Join(c.Data, "profile.json"), true); e != nil {
			return true, e
		}
		_, e = findMasterProfile()
		return true, e
	}
	if len(args) == 4 && args[0] == "-service" {
		return true, service(args[1], args[2], args[3])
	}
	if len(args) == 3 && args[0] == "-supervise" {
		return true, supervise(args[1], args[2])
	}
	if len(args) == 4 && args[0] == "-activate" {
		return true, activate(args[1], args[2], args[3])
	}
	return false, nil
}

func syncServiceDir(v string) error {
	f, e := os.Open(v)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
