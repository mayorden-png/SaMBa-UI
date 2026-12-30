//go:build linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestNativeStand231(t *testing.T) {
	if os.Getenv("ISOLATED_231") != "chroot" || readLabel("/run/stand-marker") != "private lab" || os.Getuid() != 0 {
		t.Skip("requires isolated test root")
	}
	ctx := context.Background()
	routerRun = "/opt/var/sample"
	routerConf = "/opt/etc/smb.conf"
	media = "/tmp/root"
	serverInterfaces = "127.0.0.1"
	Networks = "127.0.0.1"
	for _, d := range []string{routerRun + "/private", routerRun + "/log", routerRun + "/run", routerRun + "/state", routerRun + "/cache", media + "/share", "/opt/var/trial", "/run/lock"} {
		if e := os.MkdirAll(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(media+"/share/keep", []byte("original"), 0600); e != nil {
		t.Fatal(e)
	}
	conf := "[global]\n    workgroup = WORKGROUP\n    netbios name = LABSERVER\n    server role = standalone server\n    interfaces = 127.0.0.1\n    bind interfaces only = yes\n    hosts allow = 127.0.0.1\n    map to guest = Never\n    private dir = " + routerRun + "/private\n    pid directory = " + routerRun + "/run\n    passdb backend = tdbsam:" + routerRun + "/private/passdb.tdb\n    printing = bsd\n    load printers = no\n    printcap name = /dev/null\n    smb ports = 1445\n    smb encrypt = desired\n    state directory = " + routerRun + "/state\n    cache directory = " + routerRun + "/cache\n"
	d, e := parse([]byte(conf))
	if e != nil {
		t.Fatal("parse")
	}
	m := &Manager{conf: routerConf, root: media, data: "/opt/var/trial"}
	src, e := d.edit(Share{Name: "Lab", Path: media + "/share", Readers: []string{"trial1"}, Writers: []string{"trial1"}}, true, map[string]bool{"trial1": true}, func(p string) (string, error) { return p, nil })
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(routerConf, src, 0600); e != nil {
		t.Fatal(e)
	}
	run := func(command string, args ...string) {
		c := exec.Command(command, args...)
		if strings.HasSuffix(command, "smbpasswd") {
			pw := rand.Text()
			c.Stdin = strings.NewReader(pw + "\n" + pw + "\n")
		}
		if e := c.Run(); e != nil {
			t.Fatal("command failed", command, e)
		}
	}
	run("/opt/bin/smbpasswd", "-s", "-c", routerConf, "-a", "trial1")
	run("/opt/sbin/smbd", "-D", "-l", routerRun+"/log", "-s", m.conf)
	time.Sleep(time.Second)
	defer func() {
		if pid, err := m.master(); err == nil {
			p, _ := os.FindProcess(pid)
			_ = p.Kill()
		}
	}()
	if e = m.checkLayout(); e != nil {
		t.Fatal("layout", e)
	}
	if _, e = m.master(); e != nil {
		t.Fatal("master", e)
	}
	s := Server{m: m, adminManagement: true, web: &webAuth{credentials: map[string]credential{"trialadmin": {}}}}
	before, e := s.fullImage(ctx, src)
	if e != nil {
		t.Fatal("snapshot", e)
	}
	t.Log("snapshot ok")
	for _, key := range []string{"", "isolated-fixture-protection"} {
		var file []byte
		if key == "" {
			file, e = packTar(before)
		} else {
			file, e = sealAndVerify(before, key)
		}
		if e != nil {
			t.Fatal(e)
		}
		b, e := parseArchive(file, key)
		if e != nil {
			t.Fatal(e)
		}
		if key != "" {
			if _, e = parseArchive(file, "wrong"); e == nil {
				t.Fatal("bad password accepted")
			}
		}
		if _, e = parseArchive(file[:len(file)-9], key); e == nil {
			t.Fatal("damaged archive accepted")
		}
		if e = os.Chmod(media+"/share", 0750); e != nil {
			t.Fatal(e)
		}
		p, e := m.planRestore(b)
		if e != nil {
			t.Fatal("rights", e)
		}
		if e = s.inspectFull(ctx, b, &p); e != nil {
			t.Fatal("verify", e)
		}
		t.Log("compatible snapshot")
		if key != "" {
			incompatible := b
			incompatible.Config = bytes.ReplaceAll(b.Config, []byte("127.0.0.1"), []byte("127.0.0.2"))
			if compatibleConfig(&p, incompatible) == nil {
				t.Fatal("different binding")
			}
			bad := p
			bad.next = []byte("[broken\n")
			if err := s.restoreFull(ctx, b, bad); err == nil {
				t.Fatal("accepted invalid test profile")
			}
			if now, err := m.snapshot(); err != nil || !bytes.Equal(now, p.old) {
				t.Fatal("expected original smb.conf")
			}
			if _, err := m.master(); err != nil {
				t.Fatal("service not rolled back", err)
			}
			if st, _ := os.Stat(media + "/share"); st.Mode().Perm() != 0750 {
				t.Fatal("rollback chmod")
			}
			t.Log("rolled back config, passdb and directory mode")
			p, e = m.planRestore(b)
			if e != nil {
				t.Fatal(e)
			}
			if e = s.inspectFull(ctx, b, &p); e != nil {
				t.Fatal(e)
			}
		}
		if err := s.restoreFull(ctx, b, p); err != nil {
			if pid, e := m.master(); e == nil {
				for _, ch := range sambaTree(pid) {
					t.Log("daemon", readLabel(fmt.Sprintf("/proc/%d/comm", ch)))
				}
			}
			t.Fatal("restore", err)
		}
		st, err := os.Stat(media + "/share")
		if err != nil || st.Mode().Perm() != 0700 {
			t.Fatal("directory mode")
		}
		if body, err := os.ReadFile(media + "/share/keep"); err != nil || !bytes.Equal(body, []byte("original")) {
			t.Fatal("user data")
		}
	}
	fmt.Println("FULL_SAMBA_NATIVE_OK")

}
