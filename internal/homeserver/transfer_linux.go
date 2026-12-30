// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Local endpoints on роутер. Never inherit a proxy, follow redirects or pass
// browser credentials. Only the numeric counters leave the sampler.
var qbtInfo string
var torrList string

var meterClient = http.Client{
	Timeout:       750 * time.Millisecond,
	Transport:     &http.Transport{MaxConnsPerHost: 1, IdleConnTimeout: 15 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func localMeter(address, action string, dst any) string {
	if address == "" {
		return "Локальный API не обнаружен"
	}
	method := http.MethodGet
	if action != "" {
		method = http.MethodPost
	}
	req, err := http.NewRequest(method, address, strings.NewReader(action))
	if err != nil {
		return "Некорректный адрес API"
	}
	if action != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := meterClient.Do(req)
	if err != nil {
		return "Локальный API не отвечает"
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return "API требует авторизацию"
	}
	if res.StatusCode != 200 {
		return "API: " + res.Status
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if len(raw) > limit {
		return "Ответ API больше 1 МБ"
	}
	if err != nil || json.Unmarshal(raw, dst) != nil {
		return "API не вернул данные JSON"
	}
	return ""
}

type wireStats struct {
	Down     *float64 `json:"dl_info_speed"`
	Up       *float64 `json:"up_info_speed"`
	Received *uint64  `json:"dl_info_data"`
	Sent     *uint64  `json:"up_info_data"`
}

type torrentStats struct {
	Hash     string   `json:"hash"`
	TorrHash string   `json:"torrs_hash"`
	State    string   `json:"stat_string"`
	Down     *float64 `json:"download_speed"`
	Up       *float64 `json:"upload_speed"`
	Received *uint64  `json:"bytes_read_data"`
	Sent     *uint64  `json:"bytes_written_data"`
}

type appMeters map[string]*meterHistory
type transferBucket struct {
	at     int64
	volume netVolume
}
type meterHistory struct {
	last    map[string]netVolume
	at      int64
	buckets []transferBucket
}

func (m *appMeters) collect(apps []processActivity, now int64) {
	if *m == nil {
		*m = make(appMeters)
	}
	for name := range *m {
		found := false
		for _, app := range apps {
			if name == app.Name {
				found = true
				break
			}
		}
		if !found {
			delete(*m, name)
		}
	}
	for i := range apps {
		app := &apps[i]
		switch app.Name {
		case "Samba4":
			// SMB is measured by connection, independently of process I/O.
		case "qBittorrent", "TorrServer":
			h := (*m)[app.Name]
			if h == nil {
				h = &meterHistory{}
				(*m)[app.Name] = h
			}
			if app.Name == "qBittorrent" {
				var q wireStats
				reason := localMeter(qbtInfo, "", &q)
				app.Network = h.measure(now, map[string]wireStats{"session": q}, reason)
			} else {
				var list []torrentStats
				reason := localMeter(torrList, `{"action":"list"}`, &list)
				app.Network = h.torrents(now, list, reason)
			}
		default:
			app.Network = &appTransfer{Reason: "Нет сетевого счётчика для этого процесса"}
		}
	}
}

// TorrServer omits zero rates from its list. A live torrent can keep
// serving the player from cache while both peer rates are absent.
func (h *meterHistory) torrents(now int64, list []torrentStats, reason string) *appTransfer {
	if reason != "" {
		return h.measure(now, nil, reason)
	}
	rows := activeTransfers(list)
	elapsed := now - h.at
	if elapsed > 0 && elapsed < 2*sampleInterval.Milliseconds() {
		for id, row := range rows {
			old, ok := h.last[id]
			if !ok {
				continue
			}
			row.Down = torrentRate(row.Down, old.Received, row.Received, elapsed)
			row.Up = torrentRate(row.Up, old.Sent, row.Sent, elapsed)
			rows[id] = row
		}
	}
	out := h.measure(now, rows, "")
	out.Torrents = len(rows)
	if len(rows) > 0 && out.Down == nil && out.Up == nil {
		out.Reason = "TorrServer отвечает. Для расчёта скорости нужны два последовательных показания счётчиков."
	}
	return out
}

func torrentRate(rate *float64, previous, current *uint64, elapsed int64) *float64 {
	if rate != nil && *rate >= 0 {
		return rate
	}
	delta := counterDelta(previous, current)
	if delta == nil {
		return nil
	}
	average := float64(*delta) * 1000 / float64(elapsed)
	return &average
}

func activeTransfers(list []torrentStats) map[string]wireStats {
	rows := make(map[string]wireStats)
	for _, item := range list {
		if strings.EqualFold(item.State, "Torrent in db") {
			continue
		}
		id := item.Hash
		if id == "" {
			id = item.TorrHash
		}
		if id == "" {
			continue
		}
		rows[id] = wireStats{item.Down, item.Up, item.Received, item.Sent}
	}
	return rows
}

// A missing counter is distinct from a measured zero. Never bridge a gap
// or a reset in one direction, even when the other counter is continuous.
func counterDelta(prev, cur *uint64) *uint64 {
	if prev == nil || cur == nil || *cur < *prev {
		return nil
	}
	n := *cur - *prev
	return &n
}

func (v *netVolume) add(other netVolume) {
	if other.Received != nil {
		if v.Received == nil {
			v.Received = new(uint64)
		}
		*v.Received += *other.Received
	}
	if other.Sent != nil {
		if v.Sent == nil {
			v.Sent = new(uint64)
		}
		*v.Sent += *other.Sent
	}
}

func (h *meterHistory) measure(now int64, rows map[string]wireStats, reason string) *appTransfer {
	out := &appTransfer{Reason: reason}
	next := make(map[string]netVolume, len(rows))
	var down, up float64
	var delta netVolume
	validInterval := now > h.at && now-h.at < 2*sampleInterval.Milliseconds()
	for key, row := range rows {
		if row.Down != nil && *row.Down >= 0 {
			down += *row.Down
			out.Down = &down
		}
		if row.Up != nil && *row.Up >= 0 {
			up += *row.Up
			out.Up = &up
		}
		if row.Received == nil && row.Sent == nil {
			continue
		}
		next[key] = netVolume{row.Received, row.Sent}
		if old, ok := h.last[key]; ok && validInterval {
			delta.add(netVolume{counterDelta(old.Received, row.Received), counterDelta(old.Sent, row.Sent)})
		}
	}
	if reason == "" && out.Down == nil && out.Up == nil {
		out.Reason = "API не передал скорости"
		if len(rows) == 0 {
			out.Reason = "В API нет активных торрентов"
		}
	}
	h.last = next
	h.at = now
	at := now / 30000 * 30000
	if delta.Received != nil || delta.Sent != nil {
		if n := len(h.buckets); n == 0 || h.buckets[n-1].at != at {
			h.buckets = append(h.buckets, transferBucket{at: at})
		}
		h.buckets[len(h.buckets)-1].volume.add(delta)
	} else {
		switch {
		case reason != "":
			out.VolumeReason = reason
		case len(rows) == 0:
			out.VolumeReason = out.Reason
		case len(next) == 0:
			out.VolumeReason = "API не передал счётчики байтов"
		default:
			out.VolumeReason = "Ожидание следующего замера"
		}
	}
	out.Periods = h.window(now)
	return out
}

func (h *meterHistory) window(now int64) map[string]netVolume {
	var out appTransfer
	for len(h.buckets) > 0 && h.buckets[0].at < now-86400000 {
		h.buckets = h.buckets[1:]
	}
	if len(h.buckets) > 0 {
		out.Periods = make(map[string]netVolume)
		for key, period := range activityPeriods {
			var total netVolume
			for i := len(h.buckets) - 1; i >= 0 && h.buckets[i].at >= now-period; i-- {
				total.add(h.buckets[i].volume)
			}
			if total.Received != nil || total.Sent != nil {
				out.Periods[key] = total
			}
		}
	}
	return out.Periods
}

// Only query a configured port on the router itself. Some services bind
// exclusively to the primary LAN address, with the panel on a secondary IP.
func meterHost(port int, table string, local []netip.Prefix) string {
	const loop = "127.0.0.1"
	var bound string
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[3] != "0A" {
			continue
		}
		host, p, _ := strings.Cut(fields[1], ":")
		num, e := strconv.ParseUint(p, 16, 16)
		if e != nil || int(num) != port {
			continue
		}
		raw, e := strconv.ParseUint(host, 16, 32)
		if e != nil {
			continue
		}
		var ip [4]byte
		binary.NativeEndian.PutUint32(ip[:], uint32(raw))
		addr := netip.AddrFrom4(ip)
		if addr.IsLoopback() || addr.IsUnspecified() {
			return loop
		}
		for _, prefix := range local {
			if addr.IsPrivate() && addr == prefix.Addr() {
				if bound != "" && bound != addr.String() {
					return loop
				}
				bound = addr.String()
			}
		}
	}
	if bound != "" {
		return bound
	}
	return loop
}

func configureMeters(c Profile) {
	qbtInfo, torrList = "", ""
	if c.QBT == 0 && c.Torr == 0 {
		return
	}
	var local []netip.Prefix
	if endpoint, err := netip.ParseAddrPort(c.HTTPS); err == nil {
		interfaces, _ := net.Interfaces()
		for _, iface := range interfaces {
			addrs, _ := iface.Addrs()
			var prefixes []netip.Prefix
			lan := false
			for _, a := range addrs {
				if p, e := netip.ParsePrefix(a.String()); e == nil && p.Addr().Is4() {
					prefixes = append(prefixes, p)
					if p.Addr() == endpoint.Addr() {
						lan = true
					}
				}
			}
			if lan {
				local = prefixes
				break
			}
		}
	}
	raw, _ := os.ReadFile("/proc/net/tcp")
	table := string(raw)
	url := func(port int) string { return "http://" + meterHost(port, table, local) + ":" + strconv.Itoa(port) }
	if c.QBT > 0 && c.QBT <= 65535 {
		qbtInfo = url(c.QBT) + "/api/v2/transfer/info"
	}
	if c.Torr > 0 && c.Torr <= 65535 {
		torrList = url(c.Torr) + "/torrents"
	}
}
