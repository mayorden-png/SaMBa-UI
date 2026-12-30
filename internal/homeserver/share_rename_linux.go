// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

func renameShareNoReplace(root *os.Root, source, destination string) error {
	var trap uintptr
	switch runtime.GOARCH {
	case "amd64":
		trap = 316
	case "arm64", "riscv64", "loong64":
		trap = 276
	case "arm":
		trap = 382
	case "386":
		trap = 353
	default:
		return errors.New("атомарное перемещение не поддерживается")
	}
	oldDir, err := root.Open(filepath.Dir(source))
	if err != nil {
		return err
	}
	defer oldDir.Close()
	newDir, err := root.Open(filepath.Dir(destination))
	if err != nil {
		return err
	}
	defer newDir.Close()
	oldName, err := syscall.BytePtrFromString(filepath.Base(source))
	if err != nil {
		return err
	}
	newName, err := syscall.BytePtrFromString(filepath.Base(destination))
	if err != nil {
		return err
	}
	const renameNoReplace = 1
	_, _, errno := syscall.Syscall6(trap, oldDir.Fd(), uintptr(unsafe.Pointer(oldName)), newDir.Fd(), uintptr(unsafe.Pointer(newName)), renameNoReplace, 0)
	if errno != 0 {
		return &os.LinkError{Op: "renameat2", Old: source, New: destination, Err: errno}
	}
	return nil
}
