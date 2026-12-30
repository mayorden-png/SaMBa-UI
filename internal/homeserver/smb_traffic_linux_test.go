// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
)

func TestSMBWire(t *testing.T) {
	server := "203.0.113.7"
	peer := "203.0.113.8"
	line := func(ip, dest string, port, rx, tx int) string {
		return fmt.Sprintf("ipv4 2 tcp 6 120 ESTABLISHED src=%s dst=%s sport=%d dport=445 packets=15 bytes=%d src=%s dst=%s sport=445 dport=%d packets=16 bytes=%d [ASSURED] mark=0 use=2\n", ip, dest, port, rx, dest, ip, port, tx)
	}
	record := func(src string) map[netip.AddrPort]netVolume {
		t.Helper()
		rows, e := readSMBFlows(strings.NewReader(src), server)
		if e != nil {
			t.Fatal(e)
		}
		return rows
	}
	old := line(peer, server, 3456, 2788, 2517)
	ignored := line(peer, "203.0.113.1", 3456, 200, 600) + strings.Replace(old, "dport=445 ", "dport=1445 ", 1) + strings.Replace(old, "ESTABLISHED", "TIME_WAIT", 1)
	if len(record(ignored)) != 0 {
		t.Fatal("unrelated SMB endpoint or closed socket")
	}
	var m smbMeter
	base := m.measure(10000, record(old+ignored), "")
	if len(base.Peers) != 1 || base.Down != nil || len(base.Periods) != 0 {
		t.Fatal("pre-existing bytes")
	}
	w := m.measure(15000, record(line(peer, server, 3456, 68961968, 696000)), "")
	if *w.Down != float64(68961968-2788)/5 || *w.Up != float64(696000-2517)/5 {
		t.Fatal("write rate")
	}
	r := m.measure(20000, record(line(peer, server, 3456, 69064847, 67867275)), "")
	if *r.Up != float64(67867275-696000)/5 || *r.Periods["300000"].Received != 69064847-2788 || *r.Peers[0].Network.Periods["300000"].Sent != 67867275-2517 {
		t.Fatal("read volume")
	}
	if *w.Periods["300000"].Sent != 696000-2517 {
		t.Fatal("mutated old snapshot")
	}
}

func TestSMBMultichannel(t *testing.T) {
	a := netip.MustParseAddrPort("203.0.113.15:5000")
	b := netip.MustParseAddrPort("203.0.113.15:5010")
	c := netip.MustParseAddrPort("203.0.113.16:5000")
	vol := func(d, u uint64) netVolume { return netVolume{&d, &u} }
	var m smbMeter
	m.measure(5000, map[netip.AddrPort]netVolume{a: vol(200, 100), b: vol(80, 0), c: vol(50, 5)}, "")
	r := m.measure(10000, map[netip.AddrPort]netVolume{a: vol(400, 200), b: vol(180, 10), c: vol(60, 15)}, "")
	if len(r.Peers) != 2 || *r.Down != 62 || *r.Up != 24 || *r.Peers[0].Network.Down != 60 || *r.Peers[1].Network.Up != 2 {
		t.Fatal("per IP aggregation")
	}
	r = m.measure(15000, map[netip.AddrPort]netVolume{a: vol(410, 0), b: vol(180, 10)}, "")
	if *r.Down != 2 || *r.Up != 0 || r.Peers[1].Online {
		t.Fatal("reset or close")
	}
	r = m.measure(20000, nil, "нет данных")
	if r.Down != nil || r.Peers[0].Online || *r.Periods["300000"].Received != 320 {
		t.Fatal("history")
	}
	r = m.measure(25000, map[netip.AddrPort]netVolume{a: vol(900, 600)}, "")
	if r.Up != nil || *r.Periods["300000"].Sent != 120 {
		t.Fatal("new connection")
	}
	r = m.measure(400000, nil, "")
	if len(r.Periods) != 2 || len(r.Peers) != 2 || r.Peers[1].Network.Periods["3600000"].Sent == nil {
		t.Fatal("period")
	}
	if r = m.measure(87000000, nil, ""); len(m.clients) != 0 || len(r.Periods) > 0 {
		t.Fatal("expiration")
	}
}
