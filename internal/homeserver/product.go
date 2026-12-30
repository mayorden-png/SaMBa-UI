// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
)

//go:embed VERSION
var versionText string

func Version() string { return strings.TrimSpace(versionText) }

type productState struct {
	events          eventStore
	mu              sync.Mutex
	busy            sync.Mutex
	feed, key, base string
	view            updateView
}

func (s *Server) StartProduct() {
	s.product.events.init(s.m.data)
	s.enableMonitor()
	go s.renew()
	s.event("system", "info", "Панель запущена · "+Version(), "")
}
func (s *Server) registerProduct(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/updates", s.releaseAPI)
	mux.HandleFunc("POST /api/updates", s.releaseAPI)
	mux.HandleFunc("GET /api/events", s.eventList)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) { answer(w, map[string]string{"version": Version()}, nil) })
}

func Utility(args []string) bool {
	if len(args) == 1 {
		switch args[0] {
		case "-version":
			fmt.Println(Version())
			return true
		case "-discover":
			_ = json.NewEncoder(os.Stdout).Encode(system)
			return true
		}
	}
	return false
}

func Operation(args []string) (bool, error) {
	if ok, e := managedCommand(args); ok || e != nil {
		return ok, e
	}
	return toolMode(args)
}
