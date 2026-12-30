//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"errors"
)

func (*Manager) applyMediaGroups(_, _ []byte) (func(bool) error, error) {
	return nil, errors.New("группы записи MEDIA применяются только на Linux")
}

func (*Manager) recoverMediaRights() error { return nil }
func syncDirectory(string) error           { return nil }
func (*Manager) backupAccess(context.Context, []byte) ([]byte, error) {
	return nil, errors.New("архив прав MEDIA требует Linux")
}
func RestoreBackupAccess([]byte, string, string) error {
	return errors.New("восстановление прав на отдельную копию требует Linux")
}
func (*Manager) readAccess(context.Context, string, map[string]string, *readAccessResult) error {
	return errors.New("проверка прав MEDIA требует Linux")
}
