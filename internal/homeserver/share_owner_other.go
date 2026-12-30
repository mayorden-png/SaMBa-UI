//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"io/fs"
	"os"
)

func preserveFileOwner(*os.File, fs.FileInfo) error { return nil }
