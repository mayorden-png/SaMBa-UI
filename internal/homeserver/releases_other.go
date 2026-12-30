//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import "net/http"

func (s *Server) enableMonitor() {}
func (s *Server) releaseAPI(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "Только Linux", 501)
}
