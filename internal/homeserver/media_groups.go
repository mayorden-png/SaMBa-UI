// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type mediaWriteGroup struct {
	name, path string
	members    []string
}

func mediaGroupName(share string) string {
	name := strings.ReplaceAll(strings.ToLower(share), "-", "_")
	if len(name) > 24 || name != strings.ToLower(share) {
		sum := sha256.Sum256([]byte(strings.ToLower(share)))
		name = name[:min(15, len(name))] + fmt.Sprintf("_%x", sum[:4])
	}
	return "hs_" + name + "_rw"
}

func managedMediaGroup(value string) string {
	name, ok := strings.CutPrefix(value, "+hs_")
	if ok && strings.HasSuffix(name, "_rw") && safeName.MatchString("hs_"+name) {
		return "hs_" + name
	}
	return ""
}

func mediaGroupConfig(raw []byte, root string) ([]byte, map[string]mediaWriteGroup, error) {
	doc, err := parse(raw)
	if err != nil {
		return nil, nil, err
	}
	plan := map[string]mediaWriteGroup{}
	paths := map[string]bool{}
	var output strings.Builder
	start := 0
	for _, section := range doc.sections {
		v := doc.settings(section)
		if v["path"] == "" {
			continue
		}
		if !safeName.MatchString(section.name) || !inside(root, v["path"]) || paths[v["path"]] ||
			!strings.EqualFold(v["read only"], "yes") || v["force user"] != "" || len(users(v["valid users"])) == 0 {
			return nil, nil, fmt.Errorf("у ресурса %s нестандартные параметры доступа", section.name)
		}
		paths[v["path"]] = true
		name := managedMediaGroup(v["force group"])
		if name == "" {
			if v["force group"] != "" {
				return nil, nil, fmt.Errorf("у ресурса %s уже задана другая основная группа", section.name)
			}
			name = mediaGroupName(section.name)
		}
		if _, duplicate := plan[name]; duplicate {
			return nil, nil, errors.New("два ресурса используют одну группу записи")
		}
		legacy := map[string]bool{}
		for _, user := range users(v["admin users"]) {
			legacy[user] = true
		}
		allowed := map[string]bool{}
		for _, user := range users(v["valid users"]) {
			allowed[user] = true
		}
		for _, user := range users(v["read list"]) {
			delete(allowed, user)
		}
		share := mediaWriteGroup{name: name, path: v["path"]}
		for _, user := range users(v["write list"]) {
			if !safeName.MatchString(user) {
				return nil, nil, fmt.Errorf("нестандартный список записи ресурса %s", section.name)
			}
			if allowed[user] && !legacy[user] && !protectedSambaUser(user) {
				share.members = append(share.members, user)
			}
		}
		sort.Strings(share.members)
		plan[name] = share
		settings := map[string]string{"force group": "+" + name}
		for _, mask := range []struct {
			key    string
			needed uint64
		}{{"force create mode", 0020}, {"force directory mode", 0030}} {
			var existing uint64
			if value := v[mask.key]; value != "" {
				existing, err = strconv.ParseUint(value, 8, 12)
				if err != nil {
					return nil, nil, fmt.Errorf("нестандартная маска прав ресурса %s", section.name)
				}
			}
			if existing&mask.needed != mask.needed {
				settings[mask.key] = fmt.Sprintf("%04o", existing|mask.needed)
			}
		}
		if v["vfs objects"] == "" {
			settings["vfs objects"] = "streams_xattr"
		}
		for _, line := range doc.lines[start : section.from+1] {
			output.WriteString(line.raw)
		}
		for _, line := range doc.lines[section.from+1 : section.to] {
			if value, changed := settings[line.key]; changed {
				delete(settings, line.key)
				if v[line.key] != value {
					fmt.Fprintf(&output, "    %s = %s%s", line.key, value, doc.newline)
					continue
				}
			}
			output.WriteString(line.raw)
		}
		if len(settings) > 0 && !strings.HasSuffix(output.String(), "\n") {
			output.WriteString(doc.newline)
		}
		for _, key := range []string{"force group", "force create mode", "force directory mode", "vfs objects"} {
			if value, needed := settings[key]; needed {
				fmt.Fprintf(&output, "    %s = %s%s", key, value, doc.newline)
			}
		}
		start = section.to
	}
	for _, line := range doc.lines[start:] {
		output.WriteString(line.raw)
	}
	return []byte(output.String()), plan, nil
}

func explicitMediaGroups(raw []byte) (map[string]string, error) {
	doc, err := parse(raw)
	if err != nil {
		return nil, err
	}
	groups := map[string]string{}
	for _, section := range doc.sections {
		settings := doc.settings(section)
		if name := managedMediaGroup(settings["force group"]); name != "" {
			groups[name] = settings["path"]
		}
	}
	return groups, nil
}
