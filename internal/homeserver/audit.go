// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

func AuditCopy(raw []byte) error { _, err := parse(raw); return err }
