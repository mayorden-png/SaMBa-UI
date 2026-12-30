// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strconv"
	"strings"
)

type backupAccessEntry struct {
	Path string      `json:"path"`
	UID  uint32      `json:"uid"`
	GID  uint32      `json:"gid"`
	Mode fs.FileMode `json:"mode"`
	Dir  bool        `json:"dir,omitempty"`
}

type backupAccess struct {
	Version  int                 `json:"version"`
	Passwd   []string            `json:"entware_users"`
	Groups   []string            `json:"entware_groups"`
	Entries  []backupAccessEntry `json:"media"`
	Reserved []string            `json:"reserved_smb_names,omitempty"`
}

func parseAccessBackup(raw []byte) (backupAccess, error) {
	var data backupAccess
	if err := json.Unmarshal(raw, &data); err != nil || data.Version != 1 {
		return data, errors.New("некорректный архив прав SMB")
	}
	paths := map[string]bool{}
	reserved := map[string]bool{}
	for _, name := range data.Reserved {
		if !safeName.MatchString(name) || name != strings.ToLower(name) || reserved[name] {
			return data, errors.New("некорректный резерв удалённого SMB-имени")
		}
		reserved[name] = true
	}
	for _, entry := range data.Entries {
		if _, err := relativeFilePath(entry.Path); err != nil || entry.Path == "" || paths[entry.Path] ||
			entry.Mode & ^(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
			return data, errors.New("некорректная запись прав MEDIA")
		}
		paths[entry.Path] = true
	}
	for _, table := range []struct {
		rows  []string
		width int
	}{{data.Passwd, 7}, {data.Groups, 4}} {
		names := map[string]bool{}
		for _, row := range table.rows {
			fields := strings.Split(row, ":")
			if len(fields) != table.width || !safeName.MatchString(fields[0]) || names[fields[0]] ||
				strings.ContainsAny(row, "\r\n\x00") {
				return data, errors.New("некорректная запись пользователя или группы")
			}
			names[fields[0]] = true
			if _, err := strconv.ParseUint(fields[2], 10, 32); err != nil {
				return data, errors.New("некорректный UID/GID")
			}
			if table.width == 7 {
				if _, err := strconv.ParseUint(fields[3], 10, 32); err != nil {
					return data, errors.New("некорректный GID пользователя")
				}
			}
		}
	}
	return data, nil
}
