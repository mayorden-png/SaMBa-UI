// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bufio"
	"bytes"
	"io"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A conntrack entry contains the original and reply tuples. Only the original
// destination identifies this SMB server; the built-in server shares port 445.
func readSMBFlows(r io.Reader, server string) (map[netip.AddrPort]netVolume, error) {
	flows := make(map[netip.AddrPort]netVolume)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, []byte("dport=445 ")) {
			continue
		}
		f := strings.Fields(string(line))
		if len(f) < 9 || f[0] != "ipv4" || f[2] != "tcp" || f[5] != "ESTABLISHED" {
			continue
		}
		var src, dst, port string
		var v netVolume
		direction := 0
		for _, field := range f[6:] {
			key, value, ok := strings.Cut(field, "=")
			if !ok {
				continue
			}
			switch key {
			case "src":
				direction++
				if direction == 1 {
					src = value
				}
			case "dst":
				if direction == 1 {
					dst = value
				}
			case "sport":
				if direction == 1 {
					port = value
				}
			case "dport":
				if direction == 1 && value != "445" {
					dst = ""
					direction = 3
				}
			case "bytes":
				size, err := strconv.ParseUint(value, 10, 64)
				if err != nil {
					continue
				}
				switch direction {
				case 1:
					v.Received = &size
				case 2:
					v.Sent = &size
				}
			}
		}
		if dst != server || direction != 2 {
			continue
		}
		client, err := netip.ParseAddrPort(src + ":" + port)
		if err == nil && client.Addr().Is4() && client.Port() != 0 {
			flows[client] = v
		}
	}
	return flows, scanner.Err()
}

type smbMeter struct {
	last    map[netip.AddrPort]netVolume
	at      int64
	clients map[netip.Addr]*meterHistory
	total   meterHistory
	server  string
}

func (m *smbMeter) sample(server string, now int64, active bool) *appTransfer {
	if server != m.server {
		*m = smbMeter{server: server}
	}
	if !active && len(m.last) == 0 {
		return m.measure(now, nil, "")
	}
	file, err := os.Open("/proc/net/nf_conntrack")
	if err == nil {
		defer file.Close()
		var rows map[netip.AddrPort]netVolume
		rows, err = readSMBFlows(file, server)
		if err == nil && len(rows) > 0 {
			return m.measure(now, rows, "")
		}
	}
	return m.measure(now, nil, "Нет счётчиков TCP 445 для текущего подключения")
}

func (m *smbMeter) measure(now int64, rows map[netip.AddrPort]netVolume, reason string) *appTransfer {
	if m.clients == nil {
		m.clients = make(map[netip.Addr]*meterHistory)
	}
	elapsed := now - m.at
	delta := make(map[netip.Addr]netVolume)
	var sum netVolume
	for socket, v := range rows {
		ip := socket.Addr()
		if m.clients[ip] == nil {
			if len(m.clients) >= 64 {
				reason = "Показаны данные для первых 64 IP"
				continue
			}
			m.clients[ip] = &meterHistory{}
		}
		d := delta[ip]
		if old, ok := m.last[socket]; ok && elapsed > 0 && elapsed < 2*sampleInterval.Milliseconds() {
			d.add(netVolume{counterDelta(old.Received, v.Received), counterDelta(old.Sent, v.Sent)})
		}
		delta[ip] = d
	}
	m.last, m.at = rows, now
	var clients []smbPeer
	for ip, h := range m.clients {
		d, online := delta[ip]
		sum.add(d)
		net := h.recordSMB(now, elapsed, d)
		if !online && len(net.Periods) == 0 {
			delete(m.clients, ip)
			continue
		}
		clients = append(clients, smbPeer{ip.String(), online, net})
	}
	sort.Slice(clients, func(i, j int) bool { return clients[i].IP < clients[j].IP })
	total := m.total.recordSMB(now, elapsed, sum)
	total.Peers = clients
	total.Reason = reason
	if len(rows) > 0 && sum.Received == nil && sum.Sent == nil && reason == "" {
		total.Reason = "Ожидание двух замеров TCP 445"
	}
	return &total
}

func (h *meterHistory) recordSMB(now, elapsed int64, delta netVolume) appTransfer {
	var out appTransfer
	if delta.Received != nil || delta.Sent != nil {
		at := now / 30000 * 30000
		if n := len(h.buckets); n == 0 || h.buckets[n-1].at != at {
			h.buckets = append(h.buckets, transferBucket{at: at})
		}
		h.buckets[len(h.buckets)-1].volume.add(delta)
		perSecond := func(n *uint64) *float64 {
			if n == nil || elapsed <= 0 {
				return nil
			}
			rate := float64(*n) * float64(time.Second/time.Millisecond) / float64(elapsed)
			return &rate
		}
		out.Down, out.Up = perSecond(delta.Received), perSecond(delta.Sent)
	}
	out.Periods = h.window(now)
	return out
}
