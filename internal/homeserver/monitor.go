// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

func monitor(m *Manager) map[string]any {
	if m.preview {
		return map[string]any{"note": "Лабораторный режим. Данные роутер не опрашиваются."}
	}
	out := map[string]any{}
	if p, err := m.master(); err == nil {
		out["pid"] = p
		var read, written uint64
		count := 0
		for _, pid := range sambaTree(p) {
			raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid))
			if err != nil {
				continue
			}
			values := numbers(raw)
			read += values["read_bytes"]
			written += values["write_bytes"]
			count++
		}
		if count > 0 {
			out["storage_read_bytes"] = read
			out["storage_write_bytes"] = written
		}
		if raw, err := command("smbstatus", "-s", m.conf, "-p"); err == nil {
			out["clients"] = string(raw)
		} else {
			raw, _ := os.ReadFile("/proc/net/tcp")
			out["clients"] = "Активные TCP-соединения SMB. Имена пользователей недоступны.\n" + tcpClients(raw)
		}
	}
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) >= 3 {
			out["load_1_5_15"] = strings.Join(fields[:3], " / ")
		}
	}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		values := numbers(raw)
		out["ram_total_kib"] = values["MemTotal"]
		out["ram_available_kib"] = values["MemAvailable"]
	}
	if m.root != "" {

		if total, available, ok := capacity(m.root); ok {
			out["media_total_bytes"] = total
			out["media_available_bytes"] = available
		}
	}
	return out
}

func tcpClients(raw []byte) string {
	endpoints := tcpEndpoints(raw)
	if len(endpoints) == 0 {
		return "Нет активных TCP-соединений"
	}
	return strings.Join(endpoints, "\n")
}

func tcpEndpoints(raw []byte) []string {
	var out []string
	for _, row := range strings.Split(string(raw), "\n") {
		f := strings.Fields(row)
		// /proc/net/tcp stores IPv4 octets in reverse order and TCP state 01 means established.
		if len(f) < 4 || f[1] != "0201A8C0:01BD" || f[3] != "01" {
			continue
		}
		address, port, ok := strings.Cut(f[2], ":")
		octets, err := hex.DecodeString(address)
		p, portErr := strconv.ParseUint(port, 16, 16)
		if ok && err == nil && len(octets) == 4 && portErr == nil {
			out = append(out, net.JoinHostPort(net.IPv4(octets[3], octets[2], octets[1], octets[0]).String(), strconv.FormatUint(p, 10)))
		}
	}
	return out
}

func numbers(raw []byte) map[string]uint64 {
	out := map[string]uint64{}
	for _, row := range strings.Split(string(raw), "\n") {
		key, value, ok := strings.Cut(row, ":")
		fields := strings.Fields(value)
		if ok && len(fields) > 0 {
			out[key], _ = strconv.ParseUint(fields[0], 10, 64)
		}
	}
	return out
}
