// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type processIO struct {
	start       string
	read, write uint64
}
type watchedProcess struct {
	name      string
	mediaOpen bool
}
type ioBucket struct {
	at     int64
	volume processVolume
}
type processSampler struct {
	traffic          appMeters
	nextScan, before time.Time
	offset           int
	watched          map[string]watchedProcess
	previous         map[string]processIO
	volumes          map[string][]ioBucket
}

func newProcessSampler() *processSampler {
	return &processSampler{volumes: map[string][]ioBucket{}}
}

func applicationName(comm string) string {
	switch name := strings.ToLower(comm); {
	case name == "smbd":
		return "Samba4"
	case strings.HasPrefix(name, "qbittorrent"):
		return "qBittorrent"
	case strings.HasPrefix(name, "torrserver"):
		return "TorrServer"
	default:
		return ""
	}
}

func processOnMedia(pid, media string) bool {
	folder := filepath.Join("/proc", pid, "fd")
	file, err := os.Open(folder)
	if err != nil {
		return false
	}
	defer file.Close()
	fds, _ := file.Readdirnames(24)
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(folder, fd))
		if err == nil && strings.HasPrefix(target, media+"/") {
			return true
		}
	}
	return false
}

func (s *processSampler) discover(media string) {
	dir, err := os.Open("/proc")
	if err != nil {
		return
	}
	defer dir.Close()
	entries, _ := dir.Readdirnames(-1)
	var pids []string
	for _, name := range entries {
		if _, err := strconv.Atoi(name); err == nil {
			pids = append(pids, name)
		}
	}
	watched := map[string]watchedProcess{}
	otherApps := map[string]bool{}
	for index := 0; index < min(len(pids), 512); index++ {
		pid := pids[(s.offset+index)%len(pids)]
		raw, err := os.ReadFile(filepath.Join("/proc", pid, "comm"))
		if err != nil {
			continue
		}
		comm := strings.TrimSpace(string(raw))
		name := applicationName(comm)
		if name == "Samba4" {
			id, _ := strconv.Atoi(pid)
			if !sambaProcess(id) {
				name = ""
			}
		}
		if name == "" && index >= 24 {
			continue
		}
		onMedia := processOnMedia(pid, media)
		if name == "" {
			if !onMedia || comm == "" || !otherApps[comm] && len(otherApps) >= 5 {
				continue
			}
			name = comm
			otherApps[name] = true
		}
		if len(watched) < 48 {
			watched[pid] = watchedProcess{name, onMedia}
		}
	}
	if len(pids) > 0 {
		s.offset = (s.offset + 24) % len(pids)
	}
	s.watched = watched
}

func parseProcessIO(raw []byte, start string) (processIO, bool) {
	values := numbers(raw)
	read, readOK := values["read_bytes"]
	write, writeOK := values["write_bytes"]
	return processIO{start, read, write}, readOK && writeOK && start != ""
}

func getProcessIO(pid string) (processIO, string) {
	dir := filepath.Join("/proc", pid)
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return processIO{}, "Нет данных о процессе"
	}
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return processIO{}, "Нет данных о процессе"
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) <= 19 {
		return processIO{}, "Нет данных о процессе"
	}
	raw, err := os.ReadFile(filepath.Join(dir, "io"))
	if os.IsPermission(err) {
		return processIO{}, "Нет прав на /proc/PID/io"
	}
	if os.IsNotExist(err) {
		return processIO{}, "Ядро не предоставляет /proc/PID/io"
	}
	if err != nil {
		return processIO{}, "Ошибка чтения /proc/PID/io"
	}
	v, ok := parseProcessIO(raw, fields[19])
	if !ok {
		return processIO{}, "Нет read_bytes или write_bytes"
	}
	return v, ""
}

func (s *processSampler) sample(media string, now time.Time) []processActivity {
	if !now.Before(s.nextScan) {
		s.discover(media)
		s.nextScan = now.Add(30 * time.Second)
	}
	deltaTime := now.Sub(s.before).Seconds()
	s.before = now
	next := map[string]processIO{}
	apps := map[string]processActivity{}
	deltas := map[string]processVolume{}
	for pid, process := range s.watched {
		current, reason := getProcessIO(pid)
		ok := reason == ""
		if !ok {
			if _, err := os.Stat(filepath.Join("/proc", pid)); err != nil {
				continue
			}
		} else {
			next[pid] = current
		}
		app := apps[process.name]
		app.Name = process.name
		if !ok {
			app.DiskReason = reason
		}
		app.MediaOpen = app.MediaOpen || process.mediaOpen
		apps[process.name] = app
		old, found := s.previous[pid]
		if !ok || !found || current.start != old.start || current.read < old.read || current.write < old.write ||
			deltaTime <= 0 || deltaTime >= 2*sampleInterval.Seconds() {
			continue
		}
		delta := deltas[process.name]
		delta.Read += current.read - old.read
		delta.Write += current.write - old.write
		deltas[process.name] = delta
	}
	s.previous = next
	var result []processActivity
	for name, app := range apps {
		if delta, ok := deltas[name]; ok {
			read, write := float64(delta.Read)/deltaTime, float64(delta.Write)/deltaTime
			app.Read, app.Write = &read, &write
			at := now.UnixMilli() / 30000 * 30000
			buckets := s.volumes[name]
			if len(buckets) == 0 || buckets[len(buckets)-1].at != at {
				buckets = append(buckets, ioBucket{at, delta})
			} else {
				entry := &buckets[len(buckets)-1].volume
				entry.Read += delta.Read
				entry.Write += delta.Write
			}
			s.volumes[name] = buckets
		}
		app.Periods = processTotals(s.volumes[name], now.UnixMilli())
		if app.Read == nil && app.DiskReason == "" {
			app.DiskReason = "Ожидание двух последовательных замеров"
		}
		result = append(result, app)
	}
	for name, buckets := range s.volumes {
		if _, ok := apps[name]; !ok {
			delete(s.volumes, name)
			continue
		}
		if len(buckets) > 2881 {
			s.volumes[name] = append([]ioBucket(nil), buckets[len(buckets)-2881:]...)
		}
	}
	s.traffic.collect(result, now.UnixMilli())
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

var activityPeriods = map[string]int64{"300000": 300000, "3600000": 3600000, "86400000": 86400000}

func processTotals(buckets []ioBucket, end int64) map[string]processVolume {
	out := map[string]processVolume{}
	for key, period := range activityPeriods {
		var total processVolume
		measured := false
		for i := len(buckets) - 1; i >= 0; i-- {
			bucket := buckets[i]
			if bucket.at < end-period {
				break
			}
			measured = true
			total.Read += bucket.volume.Read
			total.Write += bucket.volume.Write
		}
		if measured {
			out[key] = total
		}
	}
	return out
}
