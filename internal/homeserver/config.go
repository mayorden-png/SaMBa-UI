// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var Networks = "127.0.0.1" // set from the validated Samba service before use

var safeName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)
var sectionHeader = regexp.MustCompile(`^\[([^\[\]]+)\][ \t]*(?:[;#].*)?$`)

type line struct {
	raw string
	key string
	val string
}

type section struct {
	name string
	from int
	to   int
}

type document struct {
	lines    []line
	sections []section
	newline  string
}

type Share struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Readers     []string `json:"readers"`
	Writers     []string `json:"writers"`
	Disabled    bool     `json:"disabled,omitempty"`
	Description string   `json:"description,omitempty"`
}

func parse(raw []byte) (document, error) {
	d := document{newline: "\n"}
	if bytes.Contains(raw, []byte("\r\n")) {
		d.newline = "\r\n"
	}
	seen := map[string]bool{}
	for _, row := range strings.SplitAfter(string(raw), "\n") {
		if row == "" {
			continue
		}
		text := strings.TrimSpace(row)
		l := line{raw: row}
		if strings.HasPrefix(text, "[") {
			m := sectionHeader.FindStringSubmatch(text)
			if m == nil {
				return d, errors.New("неоднозначный заголовок smb.conf")
			}
			name := strings.TrimSpace(m[1])
			id := strings.ToLower(name)
			if name == "" || seen[id] {
				return d, errors.New("повтор секции smb.conf")
			}
			seen[id] = true
			if n := len(d.sections); n > 0 {
				d.sections[n-1].to = len(d.lines)
			}
			d.sections = append(d.sections, section{name: name, from: len(d.lines)})
		} else if text != "" && !strings.HasPrefix(text, "#") && !strings.HasPrefix(text, ";") {
			if k, v, ok := strings.Cut(text, "="); ok {
				l.key = strings.ToLower(strings.Join(strings.Fields(k), " "))
				l.val = strings.TrimSpace(v)
			}
		}
		d.lines = append(d.lines, l)
	}
	if n := len(d.sections); n > 0 {
		d.sections[n-1].to = len(d.lines)
	}
	return d, nil
}

func (d document) section(name string) (section, bool) {
	for _, s := range d.sections {
		if strings.EqualFold(s.name, name) {
			return s, true
		}
	}
	return section{}, false
}

func (d document) settings(s section) map[string]string {
	values := make(map[string]string)
	for _, l := range d.lines[s.from+1 : s.to] {
		if l.key != "" {
			values[l.key] = l.val
		}
	}
	return values
}

func users(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' })
}

func (d document) shares() []Share {
	var out []Share
	for _, s := range d.sections {
		if strings.EqualFold(s.name, "global") {
			continue
		}
		v := d.settings(s)
		out = append(out, Share{Name: s.name, Path: v["path"], Readers: users(v["valid users"]), Writers: users(v["write list"]), Disabled: v["available"] == "no", Description: v["comment"]})
	}
	return out
}

func validUsers(s Share, known map[string]bool) error {
	if len(s.Readers) == 0 || len(s.Readers) > 32 || len(s.Writers) > 32 {
		return errors.New("укажите хотя бы одного пользователя с доступом")
	}
	allowed := map[string]bool{}
	for _, u := range s.Readers {
		if !safeName.MatchString(u) || !known[u] || allowed[u] {
			return errors.New("список разрешённых пользователей недействителен")
		}
		allowed[u] = true
	}
	written := map[string]bool{}
	for _, u := range s.Writers {
		if !allowed[u] || written[u] {
			return errors.New("право записи требует права чтения")
		}
		written[u] = true
	}
	return nil
}

func (d document) edit(s Share, create bool, known map[string]bool, resolve func(string) (string, error)) ([]byte, error) {
	if !safeName.MatchString(s.Name) || strings.EqualFold(s.Name, "global") ||
		strings.EqualFold(s.Name, "homes") || strings.EqualFold(s.Name, "printers") ||
		strings.EqualFold(s.Name, "SambaTest") {
		return nil, errors.New("недопустимое или зарезервированное имя ресурса")
	}
	if err := validUsers(s, known); err != nil {
		return nil, err
	}
	for _, l := range d.lines {
		if l.key == "include" || l.key == "config backend" || strings.HasSuffix(strings.TrimSpace(l.raw), "\\") {
			return nil, errors.New("конфигурация содержит подключаемые файлы или продолжения строк")
		}
	}
	current, exists := d.section(s.Name)
	if create == exists {
		return nil, errors.New("ресурс уже существует или не найден")
	}
	if create {
		if !validDescription(s.Description) {
			return nil, errors.New("недопустимое описание ресурса")
		}
		path, err := resolve(s.Path)
		if err != nil {
			return nil, err
		}
		if err := d.checkOverlap("", path); err != nil {
			return nil, err
		}
		var b strings.Builder
		for _, l := range d.lines {
			b.WriteString(l.raw)
		}
		fields := []string{"", "[" + s.Name + "]", "    path = " + path,
			"    hosts allow = " + Networks, "    guest ok = no", "    read only = yes",
			"    valid users = " + strings.Join(s.Readers, " "), "    write list = " + strings.Join(s.Writers, " "),
			"    access based share enum = yes", "    nt acl support = no", "    follow symlinks = no", "    wide links = no"}
		if s.Description != "" {
			fields = append(fields, "    comment = "+s.Description)
		}
		fields = append(fields, "")
		b.WriteString(d.newline)
		b.WriteString(strings.Join(fields, d.newline))
		return []byte(b.String()), nil
	}
	old := d.settings(current)
	if s.Path != "" || old["read only"] != "yes" {
		return nil, errors.New("изменение пути или режима существующего ресурса запрещено")
	}
	if _, err := resolve(old["path"]); err != nil {
		return nil, err
	}
	writers := make(map[string]bool)
	for _, user := range s.Writers {
		writers[user] = true
	}
	var retained []string
	for _, user := range users(old["admin users"]) {
		if writers[user] {
			retained = append(retained, user)
		}
	}
	values := map[string]string{
		"valid users": strings.Join(s.Readers, " "),
		"write list":  strings.Join(s.Writers, " "),
	}
	if _, present := old["admin users"]; present {
		values["admin users"] = strings.Join(retained, " ")
	}
	var b strings.Builder
	seen := map[string]bool{}
	for i, l := range d.lines {
		if i >= current.to || i <= current.from {
			b.WriteString(l.raw)
			continue
		}
		value, managed := values[l.key]
		if !managed {
			b.WriteString(l.raw)
		} else {
			if seen[l.key] || strings.ContainsAny(l.val, "#;") {
				return nil, errors.New("неоднозначный параметр доступа")
			}
			seen[l.key] = true
			if value == l.val {
				b.WriteString(l.raw)
			} else {
				fmt.Fprintf(&b, "    %s = %s%s", l.key, value, d.newline)
			}
		}
		if i == current.to-1 {
			var missing []string
			for key := range values {
				if !seen[key] {
					missing = append(missing, key)
				}
			}
			sort.Strings(missing)
			if len(missing) > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteString(d.newline)
			}
			for _, key := range missing {
				fmt.Fprintf(&b, "    %s = %s%s", key, values[key], d.newline)
			}
		}
	}
	return []byte(b.String()), nil
}

func inside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (d document) removePublication(name string) ([]byte, error) {
	return d.updatePublication(name, "remove", "")
}

func publicationName(name string) bool {
	return safeName.MatchString(name) && !strings.EqualFold(name, "global") &&
		!strings.EqualFold(name, "homes") && !strings.EqualFold(name, "printers") &&
		!strings.EqualFold(name, "SambaTest")
}

func (d document) updatePublication(name, action, value string) ([]byte, error) {
	s, ok := d.section(name)
	if !ok || !publicationName(name) {
		return nil, errors.New("ресурс отсутствует или защищён")
	}
	for _, l := range d.lines {
		if l.key == "include" || l.key == "config backend" || strings.HasSuffix(strings.TrimSpace(l.raw), "\\") {
			return nil, errors.New("неоднозначная конфигурация")
		}
	}
	switch action {
	case "rename":
		if _, exists := d.section(value); !publicationName(value) || exists {
			return nil, errors.New("имя занято или недопустимо")
		}
	case "describe":
		if !validDescription(value) {
			return nil, errors.New("недопустимое описание ресурса")
		}
	case "enable", "disable", "remove", "relocate":
	default:
		return nil, errors.New("неизвестное действие")
	}
	var b strings.Builder
	availability := "yes"
	if action == "disable" {
		availability = "no"
	}
	seen := false
	for i, l := range d.lines {
		if i < s.from || i >= s.to {
			b.WriteString(l.raw)
			continue
		}
		switch {
		case action == "remove":
		case action == "rename" && i == s.from:
			start, end := strings.Index(l.raw, "["), strings.Index(l.raw, "]")
			b.WriteString(l.raw[:start+1] + value + l.raw[end:])
		case action == "relocate" && l.key == "path":
			if seen || strings.ContainsAny(l.val, "#;") {
				return nil, errors.New("неоднозначный path")
			}
			seen = true
			fmt.Fprintf(&b, "    path = %s%s", value, d.newline)
		case action == "describe" && l.key == "comment":
			if seen {
				return nil, errors.New("неоднозначный комментарий")
			}
			seen = true
			fmt.Fprintf(&b, "    comment = %s%s", value, d.newline)
		case (action == "enable" || action == "disable") && l.key == "available":
			if seen || strings.ContainsAny(l.val, "#;") {
				return nil, errors.New("неоднозначный параметр available")
			}
			seen = true
			fmt.Fprintf(&b, "    available = %s%s", availability, d.newline)
		default:
			b.WriteString(l.raw)
		}
		if i == s.to-1 && !seen && (action == "enable" || action == "disable") {
			if !strings.HasSuffix(l.raw, "\n") {
				b.WriteString(d.newline)
			}
			fmt.Fprintf(&b, "    available = %s%s", availability, d.newline)
		}
		if i == s.to-1 && !seen && action == "describe" {
			if !strings.HasSuffix(l.raw, "\n") {
				b.WriteString(d.newline)
			}
			fmt.Fprintf(&b, "    comment = %s%s", value, d.newline)
		}
	}
	if action == "relocate" && !seen {
		return nil, errors.New("в ресурсе нет параметра path")
	}
	return []byte(b.String()), nil
}

func validDescription(value string) bool {
	return len(value) <= 160 && !strings.ContainsAny(value, "\r\n\t\x00#;%\\")
}

func (d document) checkOverlap(current, path string) error {
	for _, entry := range d.shares() {
		if strings.EqualFold(entry.Name, current) || !filepath.IsAbs(entry.Path) {
			continue
		}
		other := filepath.Clean(entry.Path)
		if other == path || inside(other, path) || inside(path, other) {
			return errors.New("каталог пересекается с опубликованным ресурсом")
		}
	}
	return nil
}
