// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// Samba's streams_xattr default namespace. Ownership, ACLs and other extended
// attributes are deliberately inherited from the destination as before.
const smbStreamPrefix = "user.DosStream."
const maxXattrSize = 65536

func readXattrSized(read func([]byte) (int, error)) ([]byte, error) {
	size, err := read(nil)
	if err != nil {
		return nil, err
	}
	if size < 0 || size > maxXattrSize {
		return nil, errors.New("размер расширенного атрибута вне допустимых пределов")
	}
	if size == 0 {
		return []byte{}, nil
	}
	buffer := make([]byte, size)
	count, err := read(buffer)
	if err != nil {
		return nil, err
	}
	if count != size {
		return nil, errors.New("размер расширенного атрибута изменился")
	}
	return buffer, nil
}

func smbStreams(file *os.File) (map[string][]byte, error) {
	names, err := readXattrSized(func(buffer []byte) (int, error) {
		size, _, errno := syscall.Syscall(syscall.SYS_FLISTXATTR, file.Fd(), uintptr(unsafe.Pointer(unsafe.SliceData(buffer))), uintptr(len(buffer)))
		runtime.KeepAlive(file)
		if errno != 0 {
			return 0, errno
		}
		return int(size), nil
	})
	if errors.Is(err, syscall.ENOTSUP) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("список именованных потоков SMB: %w", err)
	}
	attrs := map[string][]byte{}
	for _, name := range strings.Split(string(names), "\x00") {
		if !strings.HasPrefix(name, smbStreamPrefix) {
			continue
		}
		key, err := syscall.BytePtrFromString(name)
		if err != nil {
			return nil, err
		}
		value, err := readXattrSized(func(buffer []byte) (int, error) {
			size, _, errno := syscall.Syscall6(syscall.SYS_FGETXATTR, file.Fd(), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(unsafe.SliceData(buffer))), uintptr(len(buffer)), 0, 0)
			runtime.KeepAlive(file)
			if errno != 0 {
				return 0, errno
			}
			return int(size), nil
		})
		if err != nil {
			return nil, fmt.Errorf("чтение именованного потока SMB: %w", err)
		}
		attrs[name] = value
	}
	return attrs, nil
}

func copySMBStreams(source, target *os.File) error {
	streams, err := smbStreams(source)
	if err != nil {
		return err
	}
	for name, value := range streams {
		key, err := syscall.BytePtrFromString(name)
		if err != nil {
			return err
		}
		_, _, errno := syscall.Syscall6(syscall.SYS_FSETXATTR, target.Fd(), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(unsafe.SliceData(value))), uintptr(len(value)), 0, 0)
		runtime.KeepAlive(target)
		if errno != 0 {
			return fmt.Errorf("запись именованного потока SMB: %w", errno)
		}
	}
	current, err := smbStreams(source)
	if err != nil {
		return err
	}
	if !maps.EqualFunc(streams, current, bytes.Equal) {
		return errors.New("исходные именованные потоки SMB изменились")
	}
	if err := compareSMBStreams(target, streams); err != nil {
		return err
	}
	if len(streams) > 0 {
		info, err := target.Stat()
		if err != nil {
			return err
		}
		if info.IsDir() {
			return target.Sync()
		}
	}
	return nil
}

func compareSMBStreams(target *os.File, expected map[string][]byte) error {
	actual, err := smbStreams(target)
	if err != nil {
		return err
	}
	if !maps.EqualFunc(expected, actual, bytes.Equal) {
		return errors.New("именованные потоки копии SMB не совпали")
	}
	return nil
}

func verifySMBStreams(source, target *os.File) error {
	streams, err := smbStreams(source)
	if err != nil {
		return err
	}
	return compareSMBStreams(target, streams)
}
