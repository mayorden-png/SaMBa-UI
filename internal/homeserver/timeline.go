// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Read only bounded tails, on explicit request. SMB already owns rotation.
var smbStamp = regexp.MustCompile("(?m)^\\[([0-9]{4}[/\\-][0-9]{2}[/\\-][0-9]{2} [0-9:]{8}(?:\\.[0-9]+)?)(?:,\\s*([0-9]+))?[^\\]\\n]*\\]")
var sensitiveLine = regexp.MustCompile("(?i)(pass(word|wd|phrase|db)|secret|cookie|authorization|token|key[ _-]?=|private key|credential|парол|секрет|ключ|://[^ /]+@|hash[ :]|bearer |NTLMSSP|ticket=|[a-z0-9+/=_-]{40,})")

func publicLog(raw string) string {
	var clean []string
	for _, str := range strings.Split(raw, "\n") {
		str = strings.TrimSpace(str)
		if str == "" {
			continue
		}
		if sensitiveLine.MatchString(str) {
			str = "[конфиденциальная строка скрыта]"
		}
		clean = append(clean, str)
	}
	return strings.Join(clean, "\n")
}
func smbLogRecord(at time.Time, code, raw string) Event {
	msg := publicLog(raw)
	row := Event{At: at, Category: "smb", Level: "info", Message: "Сообщение Samba", Details: msg}
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "nt_status_logon_failure") || strings.Contains(low, "nt_status_wrong_password"):
		row.Category = "auth"
		row.Level = "warning"
		row.Message = "Samba отклонила вход"
	case strings.Contains(low, "nt_status_access_denied") || strings.Contains(low, "permission denied"):
		row.Category = "security"
		row.Level = "warning"
		row.Message = "Отказано в доступе SMB"
	case strings.Contains(low, "connect to service "):
		row.Message = "Клиент подключился к сетевой папке"
		row.Level = "success"
	case strings.Contains(low, "closed connection to service"):
		row.Message = "Клиент завершил сеанс SMB"
	case strings.Contains(low, "started.") && strings.Contains(low, "smbd version"):
		row.Message = "Служба SMB запущена"
		row.Level = "success"
	case strings.Contains(low, "no space left on device"):
		row.Message = "На устройстве недостаточно места"
		row.Level = "error"
	case strings.Contains(low, "warning:") || strings.Contains(low, "warn:"):
		row.Message = "Предупреждение Samba"
		row.Level = "warning"
	case strings.Contains(low, "error:") || strings.Contains(low, "fatal:") || strings.Contains(low, "panic:"):
		row.Message = "Ошибка Samba"
		row.Level = "error"
	case code == "0" && strings.Contains(low, "warning"):
		row.Level = "warning"
		row.Message = "Предупреждение Samba"
	}
	return row
}
func parseSMBEvents(raw string) []Event {
	// Only complete Samba headers supply a date. Never substitute a request or file time.
	m := smbStamp.FindAllStringSubmatchIndex(raw, -1)
	var rows []Event
	emit := func(start, end int, at time.Time, code string) {
		if len(rows) >= 256 || start >= end {
			return
		}
		rows = append(rows, smbLogRecord(at, code, raw[start:end]))
	}
	for i, idx := range m {
		if i == 0 && strings.TrimSpace(raw[:idx[0]]) != "" {
			emit(0, idx[0], time.Time{}, "")
		}
		date := strings.ReplaceAll(raw[idx[2]:idx[3]], "/", "-")
		at, _ := time.ParseInLocation("2006-01-02 15:04:05", date, time.Local)
		code := ""
		if idx[4] >= 0 {
			code = raw[idx[4]:idx[5]]
		}
		end := len(raw)
		if i+1 < len(m) {
			end = m[i+1][0]
		}
		emit(idx[0], end, at, code)
	}
	if len(m) == 0 && strings.TrimSpace(raw) != "" {
		emit(0, len(raw), time.Time{}, "")
	}
	return rows
}
func smbEvents(dir string) ([]Event, string) {
	files, e := os.ReadDir(dir)
	if e != nil {
		return nil, "Каталог журнала SMB недоступен."
	}
	var found []os.FileInfo
	for _, file := range files {
		if !strings.HasPrefix(file.Name(), "log.") || !file.Type().IsRegular() {
			continue
		}
		if st, err := file.Info(); err == nil && st.Mode().IsRegular() {
			found = append(found, st)
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].ModTime().After(found[j].ModTime()) })
	var rows []Event
	status := ""
	for _, file := range found[:min(8, len(found))] {
		if len(rows) >= 256 {
			break
		}
		raw, err := readTail(filepath.Join(dir, file.Name()), 8192)
		if err != nil {
			status = "Часть журналов SMB недоступна."
			continue
		}
		rows = append(rows, parseSMBEvents(raw)...)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].At.After(rows[j].At) })
	return rows[:min(len(rows), 256)], status
}
func (s *Server) actionEvent(label string, args ...any) {
	category := "shares"
	switch {
	case strings.HasPrefix(label, "Учётная"):
		category = "users"
	case strings.HasPrefix(label, "Изменены права"):
		category = "access"
	case strings.HasPrefix(label, "Файлы"):
		category = "files"
	}
	// Do not store file paths, file contents or credentials.
	if category == "files" && len(args) >= 2 {
		verb := map[string]string{"copy": "копирование", "move": "перемещение", "rename": "переименование", "delete": "удаление", "mkdir": "создание каталога", "save": "сохранение", "write": "запись", "upload": "загрузка", "загрузка": "загрузка"}[fmt.Sprint(args[1])]
		if verb == "" {
			verb = "файловая операция"
		}
		if len(args) == 4 {
			label = "Файлы · %s · %s · выполнено %d из %d"
		} else {
			label = "Файлы · %s · %s"
			args = args[:2]
		}
		args[1] = verb
	}
	level := "success"
	if category == "files" && len(args) == 4 && args[2] != args[3] {
		level = "warning"
	}
	s.event(category, level, publicLog(fmt.Sprintf(label, args...)), "")
}
