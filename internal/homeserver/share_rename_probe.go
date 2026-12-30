// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"errors"
	"os"
)

// ProbeMediaRename checks the filesystem using two files in a private scratch directory.
func ProbeMediaRename(directory string) error {
	stage, err := os.MkdirTemp(directory, ".homeserver-rename-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.WriteFile("source", []byte("first"), 0600); err != nil {
		return err
	}
	if err := root.WriteFile("occupied", []byte("second"), 0600); err != nil {
		return err
	}
	if err := renameShareNoReplace(root, "source", "occupied"); !errors.Is(err, os.ErrExist) {
		return errors.New("файловая система не подтвердила атомарный отказ при занятом назначении")
	}
	if err := renameShareNoReplace(root, "source", "available"); err != nil {
		return err
	}
	data, err := root.ReadFile("occupied")
	if err != nil || string(data) != "second" {
		return errors.New("проверочный файл назначения изменился")
	}
	return nil
}
