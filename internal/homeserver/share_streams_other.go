//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"errors"
	"os"
)

func copySMBStreams(_, _ *os.File) error   { return nil }
func verifySMBStreams(_, _ *os.File) error { return nil }
func ProbeMediaStreams(string) error {
	return errors.New("проверка потоков SMB требует Linux")
}
