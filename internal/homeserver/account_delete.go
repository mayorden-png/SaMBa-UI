// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const deletedSMBPrefix = "deleted-smb-"

func (m *Manager) accountReservation(user string) string {
	return filepath.Join(m.data, "backups", deletedSMBPrefix+strings.ToLower(user))
}

func (m *Manager) ensureAccountNameAvailable(user string) error {
	if _, err := os.Lstat(m.accountReservation(user)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("имя удалённого пользователя зарезервировано для сохранения владельцев файлов")
	}
	return nil
}

func (m *Manager) checkAccountDeletion(user string) ([]byte, error) {
	accounts, err := m.routerAccounts()
	if err != nil {
		return nil, err
	}
	disabled := false
	for _, account := range accounts {
		disabled = disabled || account.Name == user && account.Disabled && !account.Protected
	}
	if !disabled {
		return nil, errors.New("сначала отключите SMB-учётную запись")
	}
	raw, err := m.snapshot()
	if err != nil {
		return nil, err
	}
	doc, err := parse(raw)
	if err != nil {
		return nil, err
	}
	if _, err := doc.replaceLabUser(user, ""); err != nil {
		return nil, err
	}
	for _, file := range []string{"/opt/etc/group", "/etc/group"} {
		group, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		for _, row := range strings.Split(string(group), "\n") {
			fields := strings.Split(row, ":")
			if len(fields) != 4 {
				continue
			}
			for _, member := range strings.Split(fields[3], ",") {
				if strings.EqualFold(strings.TrimSpace(member), user) {
					return nil, errors.New("сначала удалите пользователя из групп доступа")
				}
			}
		}
	}
	sessions, err := dashboardSMB(m.conf)
	var status dashboardStatus
	if err != nil || !parseDashboardSMB(sessions, &status) {
		return nil, errors.New("smbstatus не смог подтвердить отсутствие подключений пользователя")
	}
	for _, client := range status.Clients {
		if client.User == "" || strings.EqualFold(client.User, user) {
			return nil, errors.New("сначала закройте действующие SMB-подключения пользователя")
		}
	}
	return raw, nil
}

func (m *Manager) deleteSMBAccount(user string) error {
	raw, err := m.checkAccountDeletion(user)
	if err != nil {
		return err
	}
	configCopy, err := m.backup(raw)
	if err != nil {
		return err
	}
	snapshot, err := snapshotPassdb(context.Background())
	if err != nil {
		return err
	}
	defer os.Remove(snapshot)
	data, err := os.ReadFile(snapshot)
	if err != nil || len(data) == 0 || len(data) > 2<<20 {
		return errors.New("снимок базы SMB недоступен")
	}
	databaseCopy, err := os.OpenFile(configCopy+".passdb.tdb", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := writeFile(databaseCopy, data); err != nil {
		return err
	}
	reservation := m.accountReservation(user)
	file, err := os.OpenFile(reservation, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := writeFile(file, []byte(filepath.Base(databaseCopy.Name())+"\n")); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(reservation)); err != nil {
		return err
	}
	if _, err := command("smbpasswd", "-c", m.conf, "-x", user); err != nil {
		return errors.New("удаление Samba не подтверждено. Резерв имени и копия базы сохранены")
	}
	current, err := m.users()
	if err != nil || current[user] {
		return errors.New("не удалось подтвердить удаление. Резерв имени и копия базы сохранены")
	}
	return nil
}
