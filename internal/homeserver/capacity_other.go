//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

func capacity(string) (uint64, uint64, bool) { return 0, 0, false }

func dashboardCapacity(string) (uint64, uint64, uint64, bool) { return 0, 0, 0, false }
