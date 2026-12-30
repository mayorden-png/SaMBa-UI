// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorageAliases(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string {
		p := filepath.ToSlash(filepath.Join(dir, name))
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	media := path(strings.Repeat("a", 8) + strings.Repeat("-bbbb", 3) + "-" + strings.Repeat("c", 12))
	opt := path("tools")
	alias := path("second")
	storage := path("storage")
	extra := path("Photos")
	table := fmt.Sprintf("1 0 8:2 / %s rw - ext4 /dev/sda2 rw\n2 0 8:1 / %s rw - ext4 /dev/sda1 rw\n3 0 8:1 / %s rw - ext4 /dev/sda1 rw\n4 0 0:15 / %s rw - ubifs /dev/ubi0 rw\n5 0 8:17 / %s rw - ext4 /dev/sdb1 rw\n", media, opt, alias, storage, extra)
	got := dashboardVolumes(media, opt, []byte(table), []string{alias, media, storage, extra})
	if len(got) != 3 || got[0][0] != "MEDIA" || got[1][0] != "Entware" || got[2][0] != "Photos" {
		t.Fatal(got)
	}
}

func TestMeterBind(t *testing.T) {
	lan := netip.MustParsePrefix("172." + "20.1.1/24")
	local := []netip.Prefix{lan}
	line := func(ip string) string {
		b := netip.MustParseAddr(ip).As4()
		return fmt.Sprintf("  2: %08X:1F90 00000000:0000 0A\n", binary.NativeEndian.Uint32(b[:]))
	}
	api := line(lan.Addr().String())
	for raw, want := range map[string]string{
		api: lan.Addr().String(), api + line("127.0.0.1"): "127.0.0.1", line("172." + "20.1.5"): "127.0.0.1", line("0.0.0.0"): "127.0.0.1",
	} {
		if got := meterHost(8080, raw, local); got != want {
			t.Fatal(got, want)
		}
	}
	if meterHost(8081, api, local) != "127.0.0.1" {
		t.Fatal("unconfigured listener")
	}
}
