// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"errors"
	"sort"
	"strings"
)

type sambaAccountStatus struct {
	Name      string `json:"name"`
	Disabled  bool   `json:"disabled"`
	Protected bool   `json:"protected"`
}

func protectedSambaUser(name string) bool {
	return strings.EqualFold(name, "root") || strings.EqualFold(name, "sambatest")
}

func (m *Manager) routerAccounts() ([]sambaAccountStatus, error) {
	if _, err := m.master(); err != nil {
		return nil, err
	}
	if err := m.checkLayout(); err != nil {
		return nil, err
	}
	output, err := command("pdbedit", "-s", m.conf, "-L", "-v")
	if err != nil {
		return nil, errors.New("список учётных записей Samba недоступен")
	}
	return parseRouterAccounts(string(output))
}

func parseRouterAccounts(output string) ([]sambaAccountStatus, error) {
	list := make([]sambaAccountStatus, 0)
	pending := ""
	for _, row := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(row, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "Unix username":
			if pending != "" {
				return nil, errors.New("в выводе Samba отсутствуют флаги учётной записи")
			}
			pending = strings.TrimSpace(value)
		case "Account Flags":
			if !safeName.MatchString(pending) {
				pending = ""
				continue
			}
			flags := strings.TrimSpace(value)
			if !strings.HasPrefix(flags, "[") || !strings.HasSuffix(flags, "]") {
				return nil, errors.New("не удалось разобрать флаги Samba")
			}
			list = append(list, sambaAccountStatus{pending, strings.Contains(flags, "D"), protectedSambaUser(pending)})
			pending = ""
		}
	}
	if pending != "" {
		return nil, errors.New("в выводе Samba отсутствуют флаги учётной записи")
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, nil
}
