// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ProbeMediaStreams uses disposable files outside SMB publications on the mounted volume.
func ProbeMediaStreams(directory string) (err error) {
	stage, err := os.MkdirTemp(directory, ".homeserver-streams-probe-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(stage)) }()
	if err := os.Mkdir(filepath.Join(stage, "from"), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(stage, "to"), 0700); err != nil {
		return err
	}
	source, err := os.OpenRoot(filepath.Join(stage, "from"))
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenRoot(filepath.Join(stage, "to"))
	if err != nil {
		return err
	}
	defer target.Close()
	if err := os.Chmod(filepath.Join(stage, "to"), fs.ModeSetgid|0770); err != nil {
		return err
	}
	parent, err := target.Stat(".")
	if err != nil {
		return err
	}
	expected := parent.Sys().(*syscall.Stat_t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	const attr = "user.DosStream.HomeServerProbe:$DATA"
	marker := []byte("SaMBa UI stream probe\x00")
	for _, operation := range []string{"copy", "move"} {
		name := operation + ".txt"
		if err := source.WriteFile(name, []byte("probe"), 0600); err != nil {
			return err
		}
		if err := syscall.Setxattr(filepath.Join(stage, "from", name), attr, marker, 0); err != nil {
			return err
		}
		if err := transferBatchItem(ctx, source, target, operation, name, name, name); err != nil {
			return err
		}
		file, err := target.Open(name)
		if err != nil {
			return err
		}
		streams, readErr := smbStreams(file)
		info, statErr := file.Stat()
		if err := errors.Join(readErr, statErr, file.Close()); err != nil {
			return err
		}
		actual := info.Sys().(*syscall.Stat_t)
		if !bytes.Equal(streams[attr], marker) || actual.Uid != expected.Uid || actual.Gid != expected.Gid ||
			info.Mode().Perm() != parent.Mode().Perm()&0666 {
			return errors.New("проверочный поток или права назначения отличаются")
		}
		_, err = source.Stat(name)
		if (operation == "copy" && err != nil) || (operation == "move" && !errors.Is(err, fs.ErrNotExist)) {
			return errors.New("неожиданное состояние исходного проверочного файла")
		}
	}
	return nil
}
