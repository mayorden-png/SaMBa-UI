//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"errors"
)

var errNoRestore = errors.New("для полного восстановления нужна совместимая установка Samba4 на Linux")

func (s *Server) inspectNative(context.Context, configBackup, *restorePlan) error {
	return errNoRestore
}
func (s *Server) restoreFull(context.Context, configBackup, restorePlan) error { return errNoRestore }
func (s *Server) accountState(context.Context, []byte) (string, error)         { return "", errNoRestore }
