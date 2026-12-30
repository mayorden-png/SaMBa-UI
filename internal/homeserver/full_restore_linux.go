// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

func (s *Server) accountState(ctx context.Context, raw []byte) (string, error) {
	m := s.m
	dir, e := os.MkdirTemp(m.data, ".probe-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "copy.tdb")
	if e = atomicPrivate(path, raw); e != nil {
		return "", e
	}
	// No credential data crosses the process boundary of the panel and local Samba tools.
	out, e := command("pdbedit", "-s", m.conf, "--option=passdb backend=tdbsam:"+path, "-L", "-w")
	if e != nil || len(out) == 0 {
		return "", invalidArchive
	}
	defer clear(out)
	rows := bytes.Split(bytes.TrimSpace(out), []byte{10})
	sort.Slice(rows, func(i, j int) bool { return bytes.Compare(rows[i], rows[j]) < 0 })
	sum := sha256.New()
	for _, rawRow := range rows {
		sum.Write(rawRow)
		sum.Write([]byte{10})
	}
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}
func (m *Manager) stagedAccounts(ctx context.Context, raw []byte) (string, error) {
	dir, err := os.MkdirTemp(m.data, ".validate-samba-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "passdb.tdb")
	if err = atomicPrivate(path, raw); err != nil {
		return "", err
	}
	if exec.CommandContext(ctx, routerTDBBackup, "-v", path).Run() != nil {
		return "", errors.New("не удалось подтвердить целостность passdb.tdb")
	}
	// Always use the local configuration. Only the private database is redirected.
	out, err := command("pdbedit", "-s", m.conf, "--option=passdb backend=tdbsam:"+path, "-L", "-v")
	if err != nil {
		return "", errors.New("формат passdb.tdb не поддерживается Samba на устройстве")
	}
	return identitySignature(out)
}
func identitySignature(raw []byte) (string, error) {
	var ids []string
	var user, sid string
	invalid := errors.New("не удалось сверить учётные записи и SID Samba")
	for _, row := range strings.Split(string(raw), "\n") {
		key, val, ok := strings.Cut(row, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "Unix username":
			if user != "" || !safeName.MatchString(val) || val == "root" {
				return "", invalid
			}
			user = val
		case "User SID":
			if user == "" || !strings.HasPrefix(val, "S-1-") || sid != "" {
				return "", invalid
			}
			sid = val
		case "Primary Group SID":
			if sid == "" || !strings.HasPrefix(val, "S-1-") {
				return "", invalid
			}
			ids = append(ids, user+" "+sid+" "+val)
			user = ""
			sid = ""
		}
	}
	if len(ids) == 0 || user != "" {
		return "", invalid
	}
	sort.Strings(ids)
	return strings.Join(ids, "\n"), nil
}

type dirChange struct{ before, after backupAccessEntry }

func directoryPlan(a, b backupAccess, mediaPath string, config []byte) ([]dirChange, error) {
	doc, e := parse(config)
	if e != nil {
		return nil, e
	}
	wanted := map[string]bool{}
	for _, share := range doc.shares() {
		rel, err := filepath.Rel(mediaPath, share.Path)
		if err != nil || !inside(mediaPath, share.Path) {
			return nil, invalidArchive
		}
		wanted[filepath.ToSlash(rel)] = true
	}
	existing := map[string]backupAccessEntry{}
	for _, entry := range a.Entries {
		if entry.Dir {
			existing[entry.Path] = entry
		}
	}
	var out []dirChange
	for _, entry := range b.Entries {
		if !entry.Dir || !wanted[entry.Path] {
			continue
		}
		old, ok := existing[entry.Path]
		if !ok || old.UID != entry.UID || old.GID != entry.GID || entry.Mode & ^(os.ModePerm|os.ModeSetgid) != 0 || entry.Mode.Perm()&0002 != 0 || entry.Mode.Perm()&0700 != 0700 {
			return nil, errors.New("нет каталога либо несовместимы владелец, группа или режим опубликованного каталога")
		}
		delete(wanted, entry.Path)
		if old.Mode != entry.Mode {
			out = append(out, dirChange{old, entry})
		}
	}
	if len(wanted) != 0 {
		return nil, errors.New("архив не содержит права всех опубликованных каталогов")
	}
	return out, nil
}
func (s *Server) inspectNative(ctx context.Context, v configBackup, p *restorePlan) error {
	d := p.reversible
	changes, e := directoryPlan(d.current, d.source, s.m.root, p.old)
	if e != nil {
		return e
	}
	if _, e = s.m.master(); e != nil {
		return e
	}
	if _, e = os.Stat("/opt/sbin/smbd"); e != nil {
		return errors.New("нет штатного smbd Entware")
	}
	config, e := os.CreateTemp(filepath.Dir(s.m.conf), ".check-smb-")
	if e != nil {
		return e
	}
	defer os.Remove(config.Name())
	if e = writeFile(config, p.next); e != nil {
		return e
	}
	if _, e = command("testparm", "-s", config.Name()); e != nil {
		return errors.New("testparm отклонил публикации")
	}
	current, e := s.m.stagedAccounts(ctx, d.before.Files["passdb.tdb"].Data)
	if e != nil {
		return e
	}
	next, e := s.m.stagedAccounts(ctx, v.Files["passdb.tdb"].Data)
	if e != nil {
		return e
	}
	if current != next {
		return errors.New("имя, SID или основной SID группы SMB отличаются от действующей установки")
	}
	var accounts []string
	for _, id := range strings.Split(current, "\n") {
		accounts = append(accounts, strings.Fields(id)[0])
	}
	p.Changes = append(p.Changes, "Пользователи Samba4: "+strings.Join(accounts, ", "), fmt.Sprintf("Изменятся режимы каталогов: %d. База Samba будет заменена с краткой остановкой только этого экземпляра smbd.", len(changes)))
	return nil
}
func (m *Manager) stopForRestore() error {
	pid, e := m.master()
	if e != nil {
		return e
	}
	// Refuse to relaunch an unknown startup command or any second instance.
	if !sambaProcess(pid) {
		return errors.New("не подтверждён отдельный экземпляр Samba4")
	}
	args := strings.Split(strings.TrimRight(readLabel(fmt.Sprintf("/proc/%d/cmdline", pid)), "\x00"), "\x00")
	if !slices.Equal(args, []string{"/opt/sbin/smbd", "-D", "-l", filepath.Join(routerRun, "log"), "-s", m.conf}) && !slices.Equal(args, []string{"/opt/sbin/smbd", "-D", "-s", m.conf}) {
		return errors.New("нестандартный запуск Samba4, автоматическая замена базы заблокирована")
	}
	m.restartArgs = append([]string(nil), args[1:]...)
	workers := sambaTree(pid)
	for _, child := range workers[1:] {
		name := readLabel(fmt.Sprintf("/proc/%d/comm", child))
		if name == "smbd-notifyd" || name == "smbd-cleanupd" || name == "smbd: notifyd" || name == "smbd: cleanupd" {
			continue
		}

		return errors.New("есть активные процессы SMB. Отключите клиентов и повторите проверку")
	}
	if e = syscall.Kill(pid, syscall.SIGTERM); e != nil {
		return e
	}
	for i := 0; i < 100; i++ {
		if !slices.ContainsFunc(workers, sambaProcess) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("не подтверждена остановка экземпляра Samba4")
}
func (m *Manager) startRestored() error {
	if _, e := m.master(); e == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if len(m.restartArgs) == 0 || exec.CommandContext(ctx, "/opt/sbin/smbd", m.restartArgs...).Run() != nil {
		return errors.New("не удалось вернуть выделенную службу Samba4")
	}
	for n := 0; n < 40; n++ {
		if _, e := m.master(); e == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("не подтверждён PID Samba4")
}
func (s *Server) restoreFull(ctx context.Context, v configBackup, p restorePlan) error {
	d := p.reversible
	if s.m.preview || d == nil {
		return invalidArchive
	}
	edits, e := directoryPlan(d.current, d.source, s.m.root, p.old)
	if e != nil {
		return e
	}
	if e = s.saveFullGuard(d.before); e != nil {
		return errors.New("не удалось создать и проверить полную страховочную копию")
	}
	root, e := s.m.openMediaRoot()
	if e != nil {
		return e
	}
	defer root.Close()
	if e = ctx.Err(); e != nil {
		return e
	}
	if now, e := s.m.snapshot(); e != nil || !bytes.Equal(now, p.old) {
		return invalidArchive
	}
	db := filepath.Join(routerRun, "private", "passdb.tdb")
	original, e := os.Lstat(db)
	if e != nil || !original.Mode().IsRegular() || original.Sys().(*syscall.Stat_t).Nlink != 1 {
		return invalidArchive
	}
	if e = s.m.stopForRestore(); e != nil {
		return e
	}
	// Re-check the stopped database. Do not recover over new concurrent changes.
	raw, e := os.ReadFile(db)
	sameState := false
	if e == nil {
		// Compare logical records: tdbbackup may reorder pages.
		baseline, be := s.accountState(ctx, d.before.Files["passdb.tdb"].Data)
		now, ne := s.accountState(ctx, raw)
		sameState = be == nil && ne == nil && baseline == now
	}
	if !sameState {
		if s.m.startRestored() != nil {
			return errors.New("не подтверждён запуск исходной Samba4")
		}
		return errors.New("база изменилась во время проверки, повторите просмотр")
	}
	canReplace := true
	ops := []restoreOp{}
	replace := func(path string, old, next []byte) {
		if bytes.Equal(old, next) {
			return
		}
		ops = append(ops, restoreOp{func() error { return replaceIfEqual(path, old, next) }, func() error {
			if !canReplace {
				return invalidArchive
			}
			return replaceIfEqual(path, next, old)
		}})
	}
	replace(db, raw, v.Files["passdb.tdb"].Data)
	replace(s.m.conf, p.old, p.next)
	for _, edit := range edits {
		ops = append(ops, restoreOp{func() error { return chmodShare(root, edit.before, edit.after) }, func() error { return chmodShare(root, edit.after, edit.before) }})
	}
	verify := func(forward bool) error {
		conf := p.old
		expected := d.before
		if forward {
			conf = p.next
			expected = v
		}
		if _, err := command("testparm", "-s", s.m.conf); err != nil {
			return err
		}
		if e := s.m.startRestored(); e != nil {
			return e
		}
		if err := s.m.checkLayout(); err != nil {
			return err
		}
		actual, err := s.m.snapshot()
		if err != nil || !bytes.Equal(actual, conf) {
			return invalidArchive
		}
		if _, err = command("pdbedit", "-s", s.m.conf, "-L"); err != nil {
			return err
		}
		for _, edit := range edits {
			current := edit.before
			if forward {
				current = edit.after
			}
			if e := chmodShare(root, current, current); e != nil {
				return e
			}
		}
		probe, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		snapshot, err := snapshotPassdb(probe)
		if err != nil {
			return err
		}
		defer os.Remove(snapshot)
		actualDB, e := os.ReadFile(snapshot)
		if e != nil {
			return e
		}
		target, e := s.accountState(probe, expected.Files["passdb.tdb"].Data)
		if e != nil {
			return e
		}
		observed, e := s.accountState(probe, actualDB)
		if e != nil || observed != target {
			return invalidArchive
		}
		return nil
	}
	err, rollback := runRecovery(ops, func(forward bool) error {
		e := verify(forward)
		if forward && e != nil {
			if _, active := s.m.master(); active == nil {
				if s.m.stopForRestore() != nil {
					canReplace = false
					return invalidArchive
				}
			}
		}
		return e
	})
	if err == nil {
		return nil
	}
	if rollback != nil {
		s.event("rollback", "error", "Не удалось подтвердить откат Samba4", "Сохранена полная страховочная копия. Требуется проверка администратора.")
		return errors.New("ошибка восстановления и проверки отката. Проверьте Samba4")
	}
	s.event("rollback", "success", "Исходные параметры и база Samba4 возвращены", "")
	return errors.New("восстановление отменено, предыдущая конфигурация проверена")
}
func replaceIfEqual(path string, old, next []byte) error {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return invalidArchive
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	if bytes.Equal(raw, next) {
		return nil
	}
	if !bytes.Equal(raw, old) {
		return errors.New("обнаружено параллельное изменение")
	}
	temp, e := os.CreateTemp(filepath.Dir(path), ".recover-")
	if e != nil {
		return e
	}
	defer os.Remove(temp.Name())
	st := info.Sys().(*syscall.Stat_t)
	if e = temp.Chown(int(st.Uid), int(st.Gid)); e != nil {
		temp.Close()
		return e
	}
	if e = temp.Chmod(info.Mode().Perm()); e != nil {
		temp.Close()
		return e
	}
	if e = writeFile(temp, next); e != nil {
		return e
	}
	if e = os.Rename(temp.Name(), path); e != nil {
		return e
	}
	check, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(check, next) {
		return invalidArchive
	}
	return nil
}
func chmodShare(root *os.Root, old, next backupAccessEntry) error {
	info, e := root.Lstat(old.Path)
	if e != nil || !info.IsDir() {
		return invalidArchive
	}
	file, e := root.Open(old.Path)
	if e != nil {
		return e
	}
	defer file.Close()
	got, e := file.Stat()
	if e != nil || !os.SameFile(info, got) {
		return invalidArchive
	}
	sys := got.Sys().(*syscall.Stat_t)
	if sys.Uid != next.UID || sys.Gid != next.GID {
		return invalidArchive
	}
	if permissionBits(got.Mode()) == next.Mode {
		return nil
	}
	if permissionBits(got.Mode()) != old.Mode {
		return invalidArchive
	}
	return file.Chmod(next.Mode)
}
