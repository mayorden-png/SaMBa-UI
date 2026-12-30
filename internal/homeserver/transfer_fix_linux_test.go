// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTorrDirections(t *testing.T) {
	var h meterHistory
	sample := func(at int64, body string) *appTransfer {
		t.Helper()
		var rows []torrentStats
		if e := json.Unmarshal([]byte(body), &rows); e != nil {
			t.Fatal(e)
		}
		return h.measure(at, activeTransfers(rows), "")
	}
	sample(10000, `[{"hash":"a","download_speed":5,"bytes_read_data":30621696}]`)
	r := sample(15000, `[{"hash":"a","download_speed":5916261,"bytes_read_data":39616512}]`)
	v := r.Periods["300000"]
	if r.Down == nil || *r.Down != 5916261 || r.Up != nil || v.Received == nil || *v.Received != 8994816 || v.Sent != nil {
		t.Fatalf("missing TX: %+v", r)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"sent":null`) || strings.Contains(string(b), `"up":`) {
		t.Fatal(string(b))
	}
	sample(20000, `[{"hash":"a","bytes_written_data":5}]`)
	r = sample(25000, `[{"hash":"a","upload_speed":0,"bytes_read_data":50000000,"bytes_written_data":9}]`)
	v = r.Periods["300000"]
	if r.Down != nil || r.Up == nil || *r.Up != 0 || *v.Received != 8994816 || *v.Sent != 4 {
		t.Fatal("gap or measured zero")
	}
	r = sample(30000, `[{"hash":"a","bytes_read_data":50000005,"bytes_written_data":0}]`)
	v = r.Periods["300000"]
	if *v.Received != 8994821 || *v.Sent != 4 {
		t.Fatal("independent reset")
	}
	r = sample(40000, `[{"hash":"a","bytes_read_data":60000000,"bytes_written_data":999}]`)
	v = r.Periods["300000"]
	if *v.Received != 8994821 || *v.Sent != 4 {
		t.Fatal("bridged missing sample")
	}
	r = sample(405000, `[{"hash":"a","stat_string":"Torrent in db"}]`)
	if _, ok := r.Periods["300000"]; ok || r.Periods["3600000"].Received == nil {
		t.Fatal("wrong time window")
	}
}

func TestTorrIndependentRates(t *testing.T) {
	var h meterHistory
	down, up := 400.0, 12.0
	zero := uint64(0)
	data := map[string]wireStats{"a": {Down: &down, Received: &zero}, "b": {Up: &up, Sent: &zero}}
	h.measure(1000, data, "")
	r := h.measure(6000, data, "")
	v := r.Periods["300000"]
	if r.Down == nil || *r.Down != down || r.Up == nil || *r.Up != up || v.Received == nil || *v.Received != 0 || v.Sent == nil || *v.Sent != 0 {
		t.Fatal("separate peers, valid zero")
	}
	h.measure(11000, nil, "API")
	if len(h.measure(16000, data, "").Periods) == 0 || len(h.buckets) != 1 {
		t.Fatal("lost history on outage")
	}
}
func TestTorrMeterPlayback(t *testing.T) {
	var h meterHistory
	sample := func(at int64, raw string) *appTransfer {
		t.Helper()
		var rows []torrentStats
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatal(err)
		}
		return h.torrents(at, rows, "")
	}
	first := sample(10000, `[{"hash":"a","stat_string":"Torrent working","download_speed":544707.3048491982,"upload_speed":3930.457286654686,"bytes_read_data":1884160}]`)
	if first.Down == nil || *first.Down != 544707.3048491982 || first.Torrents != 1 {
		t.Fatal("direct API")
	}
	r := sample(15000, `[{"hash":"a","stat_string":"Torrent working","bytes_read_data":39469056}]`)
	if r.Torrents != 1 || r.Down == nil || *r.Down != 7516979.2 || r.Up != nil || *r.Periods["300000"].Received != 37584896 || r.Periods["300000"].Sent != nil {
		t.Fatal("missing peer rate or invented upload")
	}
	r = sample(20000, `[{"hash":"a","stat_string":"Torrent working","bytes_read_data":39469056}]`)
	if r.Torrents != 1 || r.Down == nil || *r.Down != 0 || r.Up != nil {
		t.Fatal("buffered playback")
	}
	r = sample(25000, `[{"hash":"a","stat_string":"Torrent working","bytes_read_data":39469156,"download_speed":3,"bytes_written_data":40}]`)
	if *r.Down != 3 || r.Up != nil {
		t.Fatal("prefer API when reported")
	}
	r = sample(30000, `[{"hash":"a","stat_string":"Torrent working","bytes_read_data":1,"bytes_written_data":65}]`)
	if r.Down != nil || r.Up == nil || *r.Up != 5 {
		t.Fatal("independent reset")
	}
	r = sample(35000, `[{"hash":"a","stat_string":"Torrent in db"}]`)
	if r.Torrents != 0 || r.Down != nil || len(r.Periods) == 0 {
		t.Fatal("idle with history")
	}
}

func TestTorrMeterGaps(t *testing.T) {
	var h meterHistory
	sample := func(ms int64, a, b uint64) *appTransfer {
		return h.torrents(ms, []torrentStats{{Hash: "a", Received: &a}, {TorrHash: "b", Received: &b}}, "")
	}
	sample(10000, 300, 800)
	r := sample(15000, 600, 1000)
	if r.Down == nil || *r.Down != 100 || r.Torrents != 2 {
		t.Fatal("two independent torrents")
	}
	r = sample(27000, 900, 1300)
	if r.Down != nil {
		t.Fatal("invalid interval")
	}
	r = h.torrents(32000, nil, "API: 503")
	if r.Torrents != 0 || r.Down != nil || r.Reason != "API: 503" {
		t.Fatal("failed API")
	}
	if r = sample(37000, 1200, 1600); r.Down != nil {
		t.Fatal("gap")
	}
}
