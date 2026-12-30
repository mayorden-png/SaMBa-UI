// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

type Profile struct {
	Name                          string
	Config                        string
	Media                         string
	Data                          string
	HTTPS                         string
	Port                          int
	Clients                       []string
	Repository, ReleaseKey, Asset string
	QBT, Torr                     int
}
type Inventory struct {
	Model, OS, Architecture          string
	Entware, Samba                   bool
	Volumes, Networks, Apps, Configs []string
}

var ActiveProfile Profile
var profileOK bool
var serverInterfaces, directPort string
var authorized []netip.Prefix
var system = Discover()

func readLabel(path string) string {
	raw, _ := os.ReadFile(path)
	return strings.Trim(strings.TrimSpace(string(raw)), "\x00\"")
}
func Discover() Inventory {
	info := Inventory{Model: readLabel("/proc/device-tree/model"), Architecture: runtime.GOARCH}
	if info.Model == "" {
		info.Model = readLabel("/sys/class/dmi/id/product_name")
	}
	if info.Model == "" {
		info.Model = "HomeServer"
	}
	for _, f := range []string{"/etc/os-release", "/etc/version", "/proc/version"} {
		for _, l := range strings.Split(readLabel(f), "\n") {
			if strings.HasPrefix(l, "PRETTY_NAME=") {
				info.OS = strings.Trim(strings.TrimPrefix(l, "PRETTY_NAME="), "\"")
				break
			}
			if f != "/etc/os-release" && len(l) > 0 {
				info.OS = l
				break
			}
		}
		if info.OS != "" {
			break
		}
	}
	info.Model = liveModel(info.Model)
	info.Entware = exists("/opt/bin/opkg")
	info.Samba = exists("/opt/sbin/smbd") && exists("/opt/bin/testparm")
	// Read the kernel mount table; never poll remote filesystems.
	for _, line := range strings.Split(readLabel("/proc/self/mountinfo"), "\n") {
		left, right, _ := strings.Cut(line, " - ")
		v, typ := strings.Fields(left), strings.Fields(right)
		if len(v) < 6 || len(typ) < 2 || !strings.HasPrefix(typ[1], "/dev/") || !strings.HasPrefix(v[4], "/") || strings.Contains(v[4], "\\") {
			continue
		}
		if v[4] != "/" && v[4] != "/opt" {
			info.Volumes = append(info.Volumes, v[4])
		}
	}
	addrs, _ := net.InterfaceAddrs()
	for _, v := range addrs {
		p, e := netip.ParsePrefix(v.String())
		if e == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
			info.Networks = append(info.Networks, p.String())
		}
	}
	for _, mask := range []string{"/opt/etc/init.d/S*", "/opt/etc/samba/*.conf", "/opt/etc/smb.conf", "/opt/etc/*/smb.conf"} {
		names, _ := filepath.Glob(mask)
		for _, n := range names {
			if strings.HasSuffix(n, ".conf") {
				if _, e := readBinding(n); e == nil {
					info.Configs = append(info.Configs, n)
				}
			} else if file, e := os.Stat(n); e == nil && file.Mode().IsRegular() && file.Mode()&0111 != 0 {
				info.Apps = append(info.Apps, filepath.Base(n))
			}
		}
	}
	sort.Strings(info.Volumes)
	return info
}
func exists(f string) bool { v, e := os.Stat(f); return e == nil && v.Mode().IsRegular() }
func readBinding(path string) (map[string]string, error) {
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	d, e := parse(raw)
	if e != nil {
		return nil, e
	}
	g, ok := d.section("global")
	if !ok {
		return nil, errors.New("нет global")
	}
	return d.settings(g), nil
}
func permitted(a netip.Addr) bool {
	if a.IsLoopback() {
		return false
	}
	for _, prefix := range authorized {
		if prefix.Contains(a) {
			return true
		}
	}
	return false
}
func PrivateAddress() string { return ActiveProfile.HTTPS }

// LoadProfile resolves immutable process-wide paths before starting samplers.
func LoadProfile(file string, router bool) error {
	profileOK = false
	if file == "" {
		if router {
			return errors.New("укажите -profile с выбранным томом и конфигурацией Samba")
		}
		return nil
	}
	var cfg Profile
	raw, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return errors.New("профиль повреждён")
	}
	if cfg.Port != 0 && (cfg.Port < 1024 || cfg.Port > 65535) {
		return errors.New("проверьте порт панели")
	}
	if cfg.HTTPS != "" {
		host, port, e := net.SplitHostPort(cfg.HTTPS)
		addr, ae := netip.ParseAddr(host)
		num, pe := strconv.Atoi(port)
		if e != nil || ae != nil || !addr.Is4() || !addr.IsPrivate() || pe != nil || num < 1024 || num > 65535 {
			return errors.New("HTTPS требует частного IPv4 и непривилегированного порта")
		}
		directPort = port
		authorized = nil
		for _, item := range cfg.Clients {
			if strings.TrimSpace(item) == "" {
				return errors.New("пустая строка клиента")
			}
			if !strings.Contains(item, "/") {
				item += "/32"
			}
			cidr, e := netip.ParsePrefix(strings.TrimSpace(item))
			if e != nil || !cidr.Addr().IsPrivate() || !cidr.Addr().Is4() || cidr.Bits() < 16 {
				return errors.New("нужен явно заданный частный адрес или подсеть /16…/32")
			}
			authorized = append(authorized, cidr.Masked())
		}
		if len(authorized) == 0 {
			return errors.New("явно укажите разрешённых клиентов")
		}
	}
	ActiveProfile = cfg
	if !router {
		return nil
	}
	if !system.Entware || !system.Samba {
		return errors.New("нужны Entware и Samba4")
	}
	for _, p := range []string{cfg.Media, cfg.Data, cfg.Config} {
		real, e := filepath.EvalSymlinks(p)
		if e != nil || p != real || !filepath.IsAbs(real) || real == "/" || strings.ContainsAny(real, "\r\n\x00") {
			return errors.New("небезопасный путь профиля")
		}
	}
	if !strings.HasPrefix(cfg.Data, "/opt/var/") || cfg.Data == cfg.Config || cfg.Media == cfg.Data || inside(cfg.Media, cfg.Data) || inside(cfg.Data, cfg.Media) || inside(cfg.Media, cfg.Config) || cfg.Media == "/opt" {
		return errors.New("служебный каталог и файлы Samba должны быть вне тома данных")
	}
	v, e := readBinding(cfg.Config)
	if e != nil {
		return e
	}
	if strings.ContainsAny(v["hosts allow"], "\r\n#;") || strings.ContainsAny(v["interfaces"], "\r\n#;") || v["interfaces"] == "" || v["hosts allow"] == "" || v["bind interfaces only"] != "yes" {
		return errors.New("нужны явные ограничения Samba interfaces и hosts allow")
	}
	private := v["private dir"]
	run := filepath.Dir(private)
	if !strings.HasPrefix(run, "/opt/") || inside(cfg.Media, run) || inside(run, cfg.Media) || strings.ContainsAny(run, "\n\r\x00#;") || filepath.Clean(run) != run || !filepath.IsAbs(run) || run == "/" || private != filepath.Join(run, "private") || v["pid directory"] != filepath.Join(run, "run") || v["passdb backend"] != "tdbsam:"+private+"/passdb.tdb" {
		return errors.New("несовместимая структура каталогов Samba4, настройки не изменены")
	}
	routerRun, routerConf, routerData, media = run, cfg.Config, cfg.Data, cfg.Media
	serverInterfaces, Networks = v["interfaces"], v["hosts allow"]
	configureMeters(cfg)
	profileOK = true
	return nil
}
func isVolumeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}

func dashboardVolumes(root, opt string, mounts []byte, volumes []string) [][2]string {
	seen := map[string]bool{}
	var out [][2]string
	paths := append([]string{root, opt}, volumes...)
	for _, item := range paths {
		real, e := filepath.EvalSymlinks(item)
		mount := findDashboardMount(mounts, real)
		// Bind mounts share a device number. Only count real block devices.
		if e != nil || mount.id == "" || seen[mount.device] || strings.HasPrefix(mount.device, "0:") || mount.filesystem == "ubifs" {
			continue
		}
		seen[mount.device] = true
		label := filepath.Base(real)
		if item == opt {
			label = "Entware"
		} else if item == root && isVolumeUUID(label) {
			label = "MEDIA"
		}
		out = append(out, [2]string{label, real})
	}
	return out
}
