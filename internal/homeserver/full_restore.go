// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type fullPlan struct {
	before          configBackup
	source, current backupAccess
	users           map[string]bool
}

func (s *Server) fullImage(ctx context.Context, conf []byte) (configBackup, error) {
	files, e := s.routerFullBackup(ctx, conf)
	if e != nil {
		return configBackup{}, e
	}
	return validatePayload(configBackup{Version: Version(), Created: time.Now(), Config: conf, SHA256: digest223(conf), Files: files})
}

// The incoming smb.conf is data, never a command file. Rebuild only supported
// publications. Never execute archive scripts or load an archive as a profile.
func compatibleConfig(p *restorePlan, v configBackup) error {
	old, err := parse(p.old)
	if err != nil {
		return err
	}
	src, err := parse(v.Config)
	if err != nil {
		return err
	}
	a, ok := old.section("global")
	b, found := src.section("global")
	if !ok || !found || !sameValues(old.settings(a), src.settings(b)) {
		return errors.New("глобальные параметры, привязки или расположение базы Samba отличаются")
	}
	if len(old.sections) != len(src.sections) {
		return errors.New("различаются разделы smb.conf")
	}
	next := p.next
	for _, share := range src.shares() {
		current, _ := parse(next)
		sec, ok := current.section(share.Name)
		if !ok {
			return invalidArchive
		}
		original, _ := src.section(share.Name)
		if !sameValues(src.settings(original), current.settings(sec)) {
			return errors.New("параметры публикации вне управляемых прав отличаются: " + share.Name)
		}
	}
	return nil
}
func sameValues(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, x := range a {
		if y, ok := b[k]; !ok || x != y {
			return false
		}
	}
	return true
}
func fullMembers(v configBackup) (backupAccess, error) {
	if len(v.Files["passdb.tdb"].Data) == 0 || len(v.Files["web-accounts.json"].Data) == 0 || len(v.Files[backupAccessName].Data) == 0 {
		return backupAccess{}, errors.New("для полного режима нужны passdb.tdb, снимок прав MEDIA и параметры панели. Для этой копии доступен режим прав")
	}
	return parseAccessBackup(v.Files[backupAccessName].Data)
}
func sameRows(a, b []string) bool {
	a = append([]string(nil), a...)
	b = append([]string(nil), b...)
	sort.Strings(a)
	sort.Strings(b)
	return strings.Join(a, "\n") == strings.Join(b, "\n")
}
func compatibleIdentities(src, cur backupAccess) error {
	if !sameRows(src.Passwd, cur.Passwd) || !sameRows(src.Groups, cur.Groups) || !sameRows(src.Reserved, cur.Reserved) {
		return errors.New("не совпадают пользователи, UID/GID, зарезервированные имена или состав групп. Сначала согласуйте локальные учётные записи")
	}
	return nil
}
func (s *Server) inspectFull(ctx context.Context, v configBackup, p *restorePlan) error {
	p.Changes = []string{"Конфигурация публикаций и правила SMB", "База учётных записей Samba4, включая пароли и блокировки", "Проверка локальных пользователей, групп и SID", "Права каталогов публикаций на существующих путях"}
	p.Excluded = []string{"Системные passwd/group, пароль администратора панели, TLS, SSH и сеть", "Содержимое и метаданные отдельных файлов, ACL и потоки на носителе", "Сценарии запуска и параметры служб"}
	src, e := fullMembers(v)
	if e != nil {
		return e
	}
	if e = compatibleConfig(p, v); e != nil {
		return e
	}
	if s.m.preview {
		return errors.New("в режиме просмотра недоступна проверка базы Samba")
	}
	before, e := s.fullImage(ctx, p.old)
	if e != nil {
		return e
	}
	cur, e := fullMembers(before)
	if e != nil {
		return e
	}
	if e = compatibleIdentities(src, cur); e != nil {
		return e
	}
	var oldAdmins, newAdmins map[string]credential
	if json.Unmarshal(before.Files["web-accounts.json"].Data, &oldAdmins) != nil || json.Unmarshal(v.Files["web-accounts.json"].Data, &newAdmins) != nil || len(oldAdmins) != 1 || len(newAdmins) != 1 {
		return errors.New("неподдерживаемая база панели")
	}
	for id := range oldAdmins {
		if _, ok := newAdmins[id]; !ok {
			return errors.New("имя администратора панели отличается · перенос заблокирован")
		}
	}
	p.reversible = &fullPlan{before: before, source: src, current: cur}
	if e = s.inspectNative(ctx, v, p); e != nil {
		return e
	}
	stamp, err := s.accountState(ctx, before.Files["passdb.tdb"].Data)
	if err != nil {
		return err
	}
	p.ID = digest223([]byte(p.ID + before.Files[backupAccessName].SHA256 + stamp + before.Files["web-accounts.json"].SHA256))
	return nil
}
func (s *Server) saveFullGuard(v configBackup) error {
	dir := filepath.Join(s.m.data, "safety")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	real, e := filepath.EvalSymlinks(dir)
	st, err := os.Stat(dir)
	if e != nil || err != nil || real != dir || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return invalidArchive
	}
	key, e := privateKey(dir)
	if e != nil {
		return e
	}
	raw, e := sealAndVerify(v, key)
	if e != nil {
		return e
	}
	path := filepath.Join(dir, "full-"+digest223(raw)[:16]+"-"+archiveName(v.Created, false))
	if e = atomicPrivate(path, raw); e != nil {
		return e
	}
	disk, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(raw, disk) {
		return invalidArchive
	}
	check, e := parseArchive(disk, key)
	if e != nil || !bytes.Equal(check.Config, v.Config) || len(v.Files) != len(check.Files) {
		return invalidArchive
	}
	for k, m := range v.Files {
		if !bytes.Equal(m.Data, check.Files[k].Data) {
			return invalidArchive
		}
	}
	s.event("backup", "success", "Проверена полная страховочная копия перед восстановлением", "")
	return nil
}

// Call undo for the failing step too: an operation may have committed before
// its postcondition failed. The recovery path never uses the cancelled request.
type restoreOp struct{ apply, undo func() error }

func runRecovery(ops []restoreOp, health func(bool) error) (error, error) {
	var cause error
	n := 0
	for i, op := range ops {
		n = i + 1
		if cause = op.apply(); cause != nil {
			break
		}
	}
	if cause == nil {
		cause = health(true)
	}
	if cause == nil {
		return nil, nil
	}
	var failure error
	for i := n - 1; i >= 0; i-- {
		failure = errors.Join(failure, ops[i].undo())
	}
	return cause, errors.Join(failure, health(false))
}
