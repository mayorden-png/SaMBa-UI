// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type panelJournal struct {
	mu    sync.Mutex
	lines []string
}

func (j *panelJournal) add(format string, args ...any) {
	message := strings.NewReplacer("\r", " ", "\n", " ").Replace(fmt.Sprintf(format, args...))
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.lines) == 200 {
		j.lines = j.lines[1:]
	}
	j.lines = append(j.lines, time.Now().Format(time.RFC3339)+"  "+message)
}

func (j *panelJournal) text() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return strings.Join(j.lines, "\n")
}
