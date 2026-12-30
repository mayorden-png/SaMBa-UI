// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import "syscall"

func capacity(path string) (uint64, uint64, bool) {
	total, _, available, ok := dashboardCapacity(path)
	return total, available, ok
}

func dashboardCapacity(path string) (uint64, uint64, uint64, bool) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0, 0, 0, false
	}
	size := uint64(s.Bsize)
	return s.Blocks * size, (s.Blocks - s.Bfree) * size, s.Bavail * size, true
}
