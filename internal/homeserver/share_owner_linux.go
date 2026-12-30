// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"io/fs"
	"os"
	"syscall"
)

func preserveFileOwner(output *os.File, original fs.FileInfo) error {
	stat := original.Sys().(*syscall.Stat_t)
	current, err := output.Stat()
	if err != nil {
		return err
	}
	owner := current.Sys().(*syscall.Stat_t)
	if stat.Uid == owner.Uid && stat.Gid == owner.Gid {
		return nil
	}
	return output.Chown(int(stat.Uid), int(stat.Gid))
}
