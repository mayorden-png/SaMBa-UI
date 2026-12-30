// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import "time"

type switchFlags struct {
	Check, Install bool
}
type updateView struct {
	Current, Available, State, Notes, Link, Status string
	Flags                                          switchFlags
	Last, Next                                     time.Time
}
