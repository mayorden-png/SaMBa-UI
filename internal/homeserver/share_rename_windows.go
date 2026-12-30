// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"os"
	"path/filepath"
	"syscall"
)

func renameShareNoReplace(root *os.Root, source, destination string) error {
	if _, err := fileInfo(root, source); err != nil {
		return err
	}
	if _, err := fileInfo(root, filepath.Dir(destination)); err != nil {
		return err
	}
	from, err := syscall.UTF16PtrFromString(filepath.Join(root.Name(), source))
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(filepath.Join(root.Name(), destination))
	if err != nil {
		return err
	}
	return syscall.MoveFile(from, to)
}
