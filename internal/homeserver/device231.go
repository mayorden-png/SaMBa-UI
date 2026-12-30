// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

// Entware may have only a POSIX TZ string. Its sign is the reverse of ISO 8601.
var posixLocal = regexp.MustCompile("^([A-Za-z]{3,16}|<[^>]{1,16}>)([+-]?)([0-9]{1,2})(?::([0-5][0-9]))?$")

func routerZone(value string) *time.Location {
	value = strings.TrimPrefix(strings.TrimSpace(value), ":")
	if value == "" || value == "Local" {
		return nil
	}
	if loc, err := time.LoadLocation(value); err == nil {
		return loc
	}
	m := posixLocal.FindStringSubmatch(value)
	if m == nil {
		return nil
	}
	h, _ := strconv.Atoi(m[3])
	mm, _ := strconv.Atoi(m[4])
	offset := 3600*h + mm*60
	if offset > 14*3600 {
		return nil
	}
	if m[2] != "-" {
		offset = -offset
	}
	return time.FixedZone(strings.Trim(m[1], "<>"), offset)
}
func init() {
	// Before serving requests or starting background goroutines.
	for _, name := range []string{"TZ", "/etc/TZ", "/etc/timezone", "/opt/etc/TZ"} {
		tz := os.Getenv("TZ")
		if name != "TZ" {
			tz = readLabel(name)
		}
		if z := routerZone(tz); z != nil {
			time.Local = z
			return
		}
		if name == "TZ" {
			if _, err := os.Stat("/etc/localtime"); err == nil && tz == "" && time.Now().Location().String() != "UTC" {
				return
			}
		}
	}
}
func liveModel(fallback string) string {
	for _, file := range []string{"/opt/bin/ndmc", "/bin/ndmc", "/sbin/ndmc", "/usr/sbin/ndmc", "/usr/bin/ndmc"} {
		if _, e := os.Stat(file); e != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		data, e := exec.CommandContext(ctx, file, "-c", "show version").Output()
		cancel()
		if e != nil {
			break
		}
		seen := map[string]string{}
		for _, row := range strings.Split(string(data), "\n") {
			k, v, ok := strings.Cut(row, ":")
			v = strings.TrimSpace(v)
			if ok && len(v) < 74 {
				seen[strings.TrimSpace(k)] = v
			}
		}
		title := strings.Fields(seen["manufacturer"])
		model := seen["hw_id"]
		if len(title) > 0 && seen["device"] != "" && model != "" {
			name := seen["device"]
			if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(title[0])) {
				name = title[0] + " " + name
			}
			return name + " " + model
		}
		break
	}
	return fallback
}
func deviceLabel(model string) (string, string) {
	p := strings.Fields(model)
	if len(p) < 2 {
		return model, ""
	}
	last := strings.Trim(p[len(p)-1], "()")
	if strings.Contains(last, "-") && strings.ContainsAny(last, "0123456789") {
		return strings.Join(p[:len(p)-1], " "), last
	}
	return model, ""
}
func serverLAN(binding string, ips []net.Addr) string {
	for _, host := range strings.FieldsFunc(binding, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' }) {
		v := strings.SplitN(host, "/", 2)[0]
		if h, _, err := net.SplitHostPort(v); err == nil {
			v = h
		}
		ip, err := netip.ParseAddr(v)
		if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.IsLoopback() {
			continue
		}
		for _, item := range ips {
			if p, err := netip.ParsePrefix(item.String()); err == nil && p.Addr() == ip {
				return v
			}
		}
	}
	return ""
}
func (d *dashboardStatus) serverInfo(now time.Time) {
	d.DeviceName, d.DeviceModel = deviceLabel(system.Model)
	d.DeviceNow = now.Local().Format(time.RFC3339)
	addrs, _ := net.InterfaceAddrs()
	// Only the explicit LAN service address, never the request peer, Host or a guessed route.
	d.ServerIP = serverLAN(ActiveProfile.HTTPS, addrs)
	if d.ServerIP == "" && ActiveProfile.HTTPS == "" {
		d.ServerIP = serverLAN(serverInterfaces, addrs)
	}
}
