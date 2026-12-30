// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestZones231(t *testing.T) {
	for _, c := range []struct{ zone, want string }{
		{"MSK-3", "2027-01-01_00-04-00"}, {"NPT-5:45", "2027-01-01_02-49-00"}, {"EST5", "2026-12-31_16-04-00"}, {"Asia/Tokyo", "2027-01-01_06-04-00"},
	} {
		loc := routerZone(c.zone)
		if loc == nil {
			t.Fatal(c.zone)
		}
		func() {
			prev := time.Local
			time.Local = loc
			defer func() { time.Local = prev }()
			now := time.Date(2026, 12, 31, 21, 4, 0, 0, time.UTC)
			for _, plain := range []bool{false, true} {
				if !strings.Contains(archiveName(now, plain), c.want) {
					t.Fatal(c.zone, archiveName(now, plain))
				}
			}
		}()
	}
	if routerZone("bad-45") != nil {
		t.Fatal("range")
	}
}
func TestNetwork231(t *testing.T) {
	lan := net.IPv4(192, 168, 9, 9)
	a := &net.IPNet{IP: lan, Mask: net.CIDRMask(24, 32)}
	for _, test := range []struct{ spec, want string }{{net.JoinHostPort(lan.String(), "8443"), lan.String()}, {"127.0.0.1:8080", ""}, {net.IPv4(10, 13, 44, 40).String(), ""}, {"1.2.3.4", ""}, {net.IPv4(192, 168, 9, 7).String(), ""}} {
		if serverLAN(test.spec, []net.Addr{a}) != test.want {
			t.Fatal(test.spec)
		}
	}
}
func TestHistory231(t *testing.T) {
	raw := "[2026/12/31 21:55:31.600000,  1] logging.c:60\n Permission denied\n[2027/01/01 00:01:07,  2] module\n one unknown message\n token=TEST-PROTECTED-VALUE"
	rec := parseSMBEvents(raw)
	if len(rec) != 2 || rec[0].Level != "warning" || rec[1].At.Year() != 2027 || !strings.Contains(rec[1].Details, "unknown message") || strings.Contains(rec[1].Details, "TEST-PROTECTED") {
		t.Fatal("SMB")
	}
	if len(parseSMBEvents("")) != 0 {
		t.Fatal("synthetic")
	}
	if runtime.GOOS == "windows" {
		return
	} // ACL-only Windows has no POSIX private mode. Persistence is exercised on Linux.
	restored := Server{}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	restored.product.events.init(dir)
	for i := 0; i < 260; i++ {
		restored.event("users", "warning", "Повтор", "")
	}
	next := Server{}
	if restored.product.events.failed {
		t.Fatal("event history was not persisted")
	}
	next.product.events.init(dir)
	if len(next.product.events.rows) != 256 {
		t.Fatal(len(next.product.events.rows))
	}
}

func TestTransaction231(t *testing.T) {
	m, b := fixture223(t)
	files, e := os.ReadDir(m.root)
	if e != nil {
		t.Fatal(e)
	}
	f := m.root + string(os.PathSeparator) + files[0].Name() + string(os.PathSeparator) + "sentinel"
	if os.WriteFile(f, []byte("stay"), 0600) != nil {
		t.Fatal("fixture")
	}
	if _, e = fullMembers(b); e == nil {
		t.Fatal("incomplete")
	}
	b.Files = map[string]backupMember{}
	for _, name := range []string{"passdb.tdb", "web-accounts.json", backupAccessName} {
		raw := []byte("test")
		if name == backupAccessName {
			raw = []byte("{\"version\":1}")
		}
		if name == "web-accounts.json" {
			raw = []byte("{}")
		}
		b.Files[name] = backupMember{raw, digest223(raw)}
	}
	for _, pw := range []string{"", "sufficient test password"} {
		var blob []byte
		if pw == "" {
			blob, e = packTar(b)
		} else {
			blob, e = sealAndVerify(b, pw)
		}
		if e != nil {
			t.Fatal(e)
		}
		if pw != "" {
			if _, e = parseArchive(blob, "bad"); e == nil {
				t.Fatal("wrong password")
			}
		}
		got, e := parseArchive(blob, pw)
		if e != nil || len(got.Files) != 3 {
			t.Fatal("full roundtrip", e)
		}
		if _, e = fullMembers(got); e != nil {
			t.Fatal(e)
		}
		if _, e = parseArchive(blob[:len(blob)/2], pw); e == nil {
			t.Fatal("partial archive")
		}
	}
	initial := []byte("old")
	current := initial
	for _, fail := range []string{"commit", "health", "none"} {
		current = initial
		cause, back := runRecovery([]restoreOp{{func() error { current = b.Config; return nil }, func() error { current = initial; return nil }}, {func() error {
			if fail == "commit" {
				return errors.New("injected")
			}
			return nil
		}, func() error { return nil }}}, func(fwd bool) error {
			if fwd && fail == "health" {
				return errors.New("injected")
			}
			return nil
		})
		if back != nil || (cause == nil) != (fail == "none") || bytes.Equal(current, initial) != (fail != "none") {
			t.Fatal(fail)
		}
	}
	if raw, err := os.ReadFile(f); err != nil || string(raw) != "stay" {
		t.Fatal("file changed")
	}
}
