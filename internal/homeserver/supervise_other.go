//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import "errors"

func managedCommand(args []string) (bool, error)           { return false, nil }
func prepareUpdate(dir, store, from string, re bool) error { return errors.New("только Linux") }
func notifyService(base string) error                      { return errors.New("только Linux") }
