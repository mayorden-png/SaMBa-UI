//go:build !linux && !windows

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"errors"
	"os"
)

func renameShareNoReplace(_ *os.Root, _, _ string) error {
	return errors.New("атомарное перемещение не поддерживается")
}
