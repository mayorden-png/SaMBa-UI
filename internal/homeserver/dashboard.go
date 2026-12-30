// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sampleInterval = 5 * time.Second
const dashboardSamples = int(24*time.Hour/sampleInterval) + 1

type dashboardSample struct {
	At          int64    `json:"at"`
	CPU         *float64 `json:"cpu,omitempty"`
	RAM         *float64 `json:"ram,omitempty"`
	Read        *float64 `json:"read,omitempty"`
	Write       *float64 `json:"write,omitempty"`
	Devices     *int     `json:"devices,omitempty"`
	Connections *int     `json:"connections,omitempty"`
	ioDuration  float64
}

type dashboardDisk struct {
	Name, Path, Filesystem    string
	Total, Used, Available    uint64
	Connected                 bool
	Device, Physical          string
	PartitionBytes, DiskBytes uint64
}

type dashboardClient struct {
	IP, Port, Name, User, Share, Dialect, Since, Access string
}

type dashboardStatus struct {
	DeviceName, DeviceModel, ServerIP, DeviceNow string
	Platform                                     *Inventory            `json:"platform,omitempty"`
	Sample                                       dashboardSample       `json:"sample"`
	RAMUsed                                      uint64                `json:"ram_used,omitempty"`
	RAMTotal                                     uint64                `json:"ram_total,omitempty"`
	Version                                      string                `json:"version,omitempty"`
	Running                                      bool                  `json:"running"`
	Clients                                      []dashboardClient     `json:"clients"`
	Disks                                        []dashboardDisk       `json:"disks"`
	Source                                       string                `json:"source,omitempty"`
	Periods                                      map[string]diskPeriod `json:"periods,omitempty"`
	Processes                                    []processActivity     `json:"processes,omitempty"`
}

type dashboardTelemetry struct {
	mu      sync.RWMutex
	status  dashboardStatus
	history []dashboardSample
}

type cpuCounters struct{ total, idle uint64 }
type diskCounters struct {
	mount   dashboardMount
	read    uint64
	written uint64
}

// StartDashboard samples independently of browsers. History stays in RAM and
// uses the same fixed bounds regardless of the number of open clients.
func (s *Server) StartDashboard(ctx context.Context) {
	if s.m.preview {
		return
	}
	go func() {
		ticker := time.NewTicker(sampleInterval)
		defer ticker.Stop()
		var beforeCPU cpuCounters
		var beforeIO diskCounters
		var previousAt time.Time
		var version string
		var nextVersionCheck time.Time
		processes := newProcessSampler()
		var smb smbMeter
		for {
			now := time.Now()
			status, cpu, counters := collectDashboard(s.m, now)
			if status.Running && version == "" && !now.Before(nextVersionCheck) {
				version = readSambaVersion(ctx)
				nextVersionCheck = now.Add(time.Minute)
			}
			if status.Running && version != "" {
				status.Version = version
			}
			if beforeCPU.total != 0 && cpu.total > beforeCPU.total && cpu.idle >= beforeCPU.idle {
				total, idle := cpu.total-beforeCPU.total, cpu.idle-beforeCPU.idle
				if idle <= total {
					value := 100 * float64(total-idle) / float64(total)
					status.Sample.CPU = &value
				}
			}
			if elapsed := now.Sub(previousAt); elapsed > 0 && elapsed < 2*sampleInterval {
				status.Sample.Read, status.Sample.Write = mediaIORates(beforeIO, counters, elapsed.Seconds())
				status.Sample.ioDuration = elapsed.Seconds()
			}
			status.Processes = processes.sample(s.m.root, now)
			if status.Running {
				meter := smb.sample(status.ServerIP, now.UnixMilli(), len(status.Clients) > 0)
				for i := range status.Processes {
					if status.Processes[i].Name == "Samba4" {
						status.Processes[i].Network = meter
						break
					}
				}
			}
			beforeCPU, beforeIO, previousAt = cpu, counters, now
			s.dashboard.mu.Lock()
			if len(s.dashboard.history) == dashboardSamples {
				s.dashboard.history = s.dashboard.history[1:]
			}
			s.dashboard.history = append(s.dashboard.history, status.Sample)
			status.Periods = summarizeDisk(s.dashboard.history, status.Sample.At)
			s.dashboard.status = status
			s.dashboard.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func readSambaVersion(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/opt/sbin/smbd", "-V")
	cmd.Env = []string{"PATH=/opt/sbin:/opt/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	output, err := cmd.Output()
	if err != nil {
		return ""
	}
	return parseSambaVersion(output)
}

func parseSambaVersion(output []byte) string {
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "Version" && len(fields[1]) <= 64 && fields[1][0] >= '0' && fields[1][0] <= '9' {
			return fields[1]
		}
	}
	return ""
}

func collectDashboard(m *Manager, now time.Time) (dashboardStatus, cpuCounters, diskCounters) {
	status := dashboardStatus{Sample: dashboardSample{At: now.UnixMilli()}}
	status.Platform = &system
	status.serverInfo(now)

	stat, _ := os.ReadFile("/proc/stat")
	memory, _ := os.ReadFile("/proc/meminfo")
	values := numbers(memory)
	if total, available := values["MemTotal"], values["MemAvailable"]; total > 0 && available > 0 && available <= total {
		status.RAMUsed, status.RAMTotal = (total-available)*1024, total*1024
		ratio := 100 * float64(total-available) / float64(total)
		status.Sample.RAM = &ratio
	}
	mounts, _ := os.ReadFile("/proc/self/mountinfo")
	var counters diskCounters
	for _, spec := range dashboardVolumes(m.root, "/opt", mounts, system.Volumes) {
		missing := dashboardDisk{Name: spec[0], Path: spec[1]}
		resolved, err := filepath.EvalSymlinks(spec[1])
		if err != nil {
			status.Disks = append(status.Disks, missing)
			continue
		}
		mount := findDashboardMount(mounts, resolved)
		if mount.filesystem != "" {
			if total, used, available, ok := dashboardCapacity(resolved); ok {
				part := dashboardDisk{Connected: true, Name: spec[0], Path: spec[1], Filesystem: mount.filesystem, Total: total, Used: used, Available: available, Device: mount.device}
				part.Physical, part.PartitionBytes, part.DiskBytes = diskLayout(mount.device)
				status.Disks = append(status.Disks, part)
			} else {
				status.Disks = append(status.Disks, missing)
			}
			if spec[1] == m.root {
				raw, _ := os.ReadFile("/proc/diskstats")
				counters = mediaDiskCounters(raw, mount)
			}
		} else {
			status.Disks = append(status.Disks, missing)
		}
	}
	if _, err := m.master(); err != nil {
		return status, parseCPU(stat), counters
	}
	status.Running = true
	if data, err := dashboardSMB(m.conf); err == nil && parseDashboardSMB(data, &status) {
		status.Source = "smbstatus"
	} else if data, err := os.ReadFile("/proc/net/tcp"); err == nil {
		status.Source = "tcp"
		endpoints := tcpEndpoints(data)
		addresses := make(map[string]bool)
		for _, endpoint := range endpoints {
			address, port, err := net.SplitHostPort(endpoint)
			if err == nil {
				addresses[address] = true
				status.Clients = append(status.Clients, dashboardClient{IP: address, Port: port, Dialect: "SMB/TCP", Access: smbAccess(address)})
			}
		}
		count := len(endpoints)
		status.Sample.Connections = &count
		devices := len(addresses)
		status.Sample.Devices = &devices
	}
	return status, parseCPU(stat), counters
}

func parseCPU(raw []byte) cpuCounters {
	line, _, _ := strings.Cut(string(raw), "\n")
	fields := strings.Fields(line)
	var out cpuCounters
	if len(fields) < 9 || fields[0] != "cpu" {
		return out
	}
	for i, field := range fields[1:9] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuCounters{}
		}
		out.total += value
		if i == 3 || i == 4 {
			out.idle += value
		}
	}
	return out
}

func mediaIORates(previous, next diskCounters, seconds float64) (*float64, *float64) {
	if previous.mount.device == "" || previous.mount != next.mount || seconds <= 0 ||
		next.read < previous.read || next.written < previous.written {
		return nil, nil
	}
	// Disk statistics express sector counts in units of 512 bytes.
	r := float64(next.read-previous.read) * 512 / seconds
	w := float64(next.written-previous.written) * 512 / seconds
	return &r, &w
}

// Linux exposes partition and device sizes in 512-byte sectors.
func diskLayout(device string) (string, uint64, uint64) {
	return deviceLayout("/sys/dev/block", device)
}

func deviceLayout(root, device string) (string, uint64, uint64) {
	major, minor, ok := strings.Cut(device, ":")
	_, errA := strconv.ParseUint(major, 10, 32)
	_, errB := strconv.ParseUint(minor, 10, 32)
	if !ok || errA != nil || errB != nil {
		return "", 0, 0
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, device))
	if err != nil {
		return "", 0, 0
	}
	size := func(dir string) uint64 {
		raw, err := os.ReadFile(filepath.Join(dir, "size"))
		if err != nil {
			return 0
		}
		sectors, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 55)
		if err != nil {
			return 0
		}
		return sectors * 512
	}
	part := size(path)
	if part == 0 {
		return "", 0, 0
	}
	if _, err := os.Stat(filepath.Join(path, "partition")); err == nil {
		path = filepath.Dir(path)
	} else if !os.IsNotExist(err) {
		return "", part, 0
	}
	return filepath.Base(path), part, size(path)
}

type dashboardMount struct{ id, device, filesystem string }

func findDashboardMount(raw []byte, target string) dashboardMount {
	for _, line := range strings.Split(string(raw), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		fields, fs := strings.Fields(left), strings.Fields(right)
		if ok && len(fields) > 4 && len(fs) > 0 && fields[4] == target {
			return dashboardMount{id: fields[0], device: fields[2], filesystem: fs[0]}
		}
	}
	return dashboardMount{}
}

func mediaDiskCounters(raw []byte, mount dashboardMount) diskCounters {
	if mount.device == "" {
		return diskCounters{}
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[0]+":"+fields[1] != mount.device {
			continue
		}
		read, readErr := strconv.ParseUint(fields[5], 10, 64)
		written, writeErr := strconv.ParseUint(fields[9], 10, 64)
		if readErr == nil && writeErr == nil {
			return diskCounters{mount: mount, read: read, written: written}
		}
		break
	}
	return diskCounters{}
}

func dashboardSMB(conf string) ([]byte, error) {
	cmd, cancel, err := fixedCommand("smbstatus", "-j", "-s", conf)
	if err != nil {
		return nil, err
	}
	defer cancel()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	const limit = 2 << 20
	raw, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	if len(raw) > limit || readErr != nil {
		cancel()
		_ = cmd.Wait()
		return nil, fmt.Errorf("данные сеансов недоступны")
	}
	return raw, cmd.Wait()
}

func parseDashboardSMB(data []byte, status *dashboardStatus) bool {
	type session struct {
		ID      string `json:"session_id"`
		Address string `json:"remote_machine"`
		Host    string `json:"hostname"`
		User    string `json:"username"`
		Dialect string `json:"session_dialect"`
	}
	var state struct {
		Version  string
		Sessions map[string]session
		Trees    map[string]struct {
			ID    string `json:"session_id"`
			Share string `json:"service"`
			Since string `json:"connected_at"`
		} `json:"tcons"`
	}
	if json.Unmarshal(data, &state) != nil || state.Sessions == nil {
		return false
	}
	status.Version = state.Version
	devices := make(map[string]bool)
	assignments := make(map[string][]dashboardClient)
	for _, tree := range state.Trees {
		if tree.Share != "" && tree.Share != "IPC$" {
			assignments[tree.ID] = append(assignments[tree.ID], dashboardClient{Share: tree.Share, Since: tree.Since})
		}
	}
	for key, sess := range state.Sessions {
		if sess.ID == "" {
			sess.ID = key
		}
		rows := assignments[sess.ID]
		if len(rows) == 0 {
			rows = []dashboardClient{{}}
		}
		ip, name, port := sess.Address, "", ""
		if host, clientPort, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(sess.Host, "ipv4:"), "ipv6:")); err == nil && net.ParseIP(host) != nil {
			ip = host
			port = clientPort
		}
		if sess.Address != "" && sess.Address != ip && net.ParseIP(sess.Address) == nil {
			name = sess.Address
		}
		if parsed := net.ParseIP(ip); parsed != nil {
			ip = parsed.String()
			devices[ip] = true
		} else {
			ip = ""
		}
		for _, row := range rows {
			row.IP, row.Name, row.User, row.Dialect = ip, name, sess.User, sess.Dialect
			row.Port = port
			row.Access = smbAccess(ip)
			status.Clients = append(status.Clients, row)
		}
	}
	sort.Slice(status.Clients, func(i, j int) bool {
		a, b := status.Clients[i], status.Clients[j]
		if a.IP != b.IP {
			return a.IP < b.IP
		}
		if a.User != b.User {
			return a.User < b.User
		}
		return a.Share < b.Share
	})
	sessions := len(state.Sessions)
	status.Sample.Connections = &sessions
	if sessions == 0 || len(devices) != 0 {
		count := len(devices)
		status.Sample.Devices = &count
	}
	return true
}

func smbAccess(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	if addr.Unmap().IsLoopback() {
		return "Локально на роутер"
	}
	return accessNetwork(addr.Unmap())
}

type dashboardUpdate struct {
	Status   dashboardStatus   `json:"status"`
	History  []dashboardSample `json:"history"`
	Presence presenceSnapshot  `json:"presence"`
}

func (s *Server) updateDashboardPresence(update *dashboardUpdate, r *http.Request, admin bool) {
	update.Presence = s.presence.update(r, admin, time.Now())
	if !admin && (s.web != nil || s.httpClients != nil || s.certClients != nil) {
		update.Status.Clients = nil
		update.Status.Processes = nil
		update.Status.Platform = nil
	}
}

func (s *Server) dashboardSnapshot(since string) dashboardUpdate {
	s.dashboard.mu.RLock()
	defer s.dashboard.mu.RUnlock()
	update := dashboardUpdate{Status: s.dashboard.status}
	after, _ := strconv.ParseInt(since, 10, 64)
	recent := update.Status.Sample.At - int64((10*time.Minute)/time.Millisecond)
	last := int64(0)
	for _, point := range s.dashboard.history {
		if point.At <= after || point.At < recent && last != 0 && point.At-last < 30000 {
			continue
		}
		update.History = append(update.History, point)
		last = point.At
	}
	return update
}

func (s *Server) dashboardLive(w http.ResponseWriter, r *http.Request) {
	update := s.dashboardSnapshot(r.URL.Query().Get("since"))
	s.updateDashboardPresence(&update, r, s.isPanelAdmin(r))
	answer(w, update, nil)
}

func (s *Server) dashboardState(w http.ResponseWriter, r *http.Request) {
	s.m.mu.Lock()
	raw, err := s.m.snapshot()
	var doc document
	var accounts map[string]bool
	accountsAvailable := false
	if err == nil {
		doc, err = parse(raw)
	}
	if err == nil {
		var accountsErr error
		accounts, accountsErr = s.m.users()
		accountsAvailable = accountsErr == nil
	}
	s.m.mu.Unlock()
	if err != nil {
		answer(w, nil, err)
		return
	}
	names := make([]string, 0, len(accounts))
	for name := range accounts {
		names = append(names, name)
	}
	sort.Strings(names)
	update := s.dashboardSnapshot("")
	loginAvailable := s.web != nil && s.web.singleAdmin
	admin := ""
	if loginAvailable {
		admin = s.web.sessionUser(r)
	}
	s.updateDashboardPresence(&update, r, admin != "")
	var certificate *certificateInfo
	if admin != "" {
		certificate = s.currentCertificate()
	}
	answer(w, map[string]any{
		"certificate": certificate,
		"preview":     s.m.preview, "read_only": !s.writes || loginAvailable && admin == "", "media": s.m.root,
		"admin_login": loginAvailable, "administrator": admin,
		"http_viewer": s.httpClients != nil,
		"media_trial": s.trial != nil && admin != "",
		"shares":      doc.shares(), "users": names, "users_available": accountsAvailable,
		"status": update.Status, "history": update.History, "presence": update.Presence,
		"backup_full": s.fullBackupAvailable(),
	}, nil)
}
