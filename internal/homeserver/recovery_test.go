// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func fixture223(t *testing.T) (*Manager, configBackup) {
	t.Helper()
	root := t.TempDir()
	if e := os.MkdirAll(filepath.Join(root, "data", "share"), 0700); e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(root, "private")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	user := "operator"
	m := &Manager{conf: filepath.Join(root, "smb.conf"), root: filepath.Join(root, "data"), data: dir, preview: true}
	known, e := m.users()
	if e != nil {
		t.Fatal(e)
	}
	for key := range known {
		if known[key] {
			user = key
			break
		}
	}
	raw := []byte("[global]\n    guest ok = no\n")
	d, e := parse(raw)
	if e != nil {
		t.Fatal(e)
	}
	file, e := d.edit(Share{Name: "Share", Path: filepath.Join(m.root, "share"), Readers: []string{user}, Writers: []string{user}, Description: "initial"}, true, known, m.resolve)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(m.conf, file, 0600); e != nil {
		t.Fatal(e)
	}
	return m, configBackup{Version: Version(), Created: time.Now(), Config: file, SHA256: digest223(file)}
}
func TestPortable230(t *testing.T) {
	m, a := fixture223(t)
	now := time.Date(2030, 7, 5, 14, 8, 7, 0, time.Local)
	if archiveName(now, true) != "SaMBa-UI_"+Version()+"_2030-07-05_14-08-07.tar.gz" {
		t.Fatal("имя")
	}
	secret := strings.Repeat("x", 20)
	for _, legacy := range []bool{false, true} {
		v := a
		if legacy {
			v.Version = ""
			v.Created = time.Time{}
		}
		raw, e := sealAndVerify(v, secret)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = parseArchive(raw, secret+"-"); e == nil {
			t.Fatal("password")
		}
		raw[len(raw)-1] ^= 1
		if _, e = parseArchive(raw, secret); e == nil {
			t.Fatal("corrupted")
		}
	}
	raw, e := packTar(a)
	if e != nil {
		t.Fatal(e)
	}
	v, e := parseArchive(raw, "")
	if e != nil || !bytes.Equal(v.Config, a.Config) {
		t.Fatal("tar", e)
	}
	raw[len(raw)-1] ^= 1
	if _, e = parseArchive(raw, ""); e == nil {
		t.Fatal("gzip trailer")
	}
	for _, typ := range []byte{tar.TypeReg, tar.TypeSymlink, tar.TypeLink, tar.TypeBlock} {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		w := tar.NewWriter(gz)
		h := tar.Header{Name: "../outside", Size: 1, Typeflag: typ}
		if typ != tar.TypeReg {
			h.Name = "smb.conf"
			h.Size = 0
			h.Linkname = "outside"
		}
		_ = w.WriteHeader(&h)
		_, _ = w.Write([]byte("X"))
		w.Close()
		gz.Close()
		if _, e = readTar(buf.Bytes()); e == nil {
			t.Fatal("unsafe tar")
		}
	}
	bad := a
	bad.Version = "999.0.1"
	if _, e = validatePayload(bad); e == nil {
		t.Fatal("future")
	}
	bad = a
	bad.Files = map[string]backupMember{"../../hook": {}}
	if _, e = validatePayload(bad); e == nil {
		t.Fatal("unlisted")
	}
	userFile := filepath.Join(m.root, "share", "protected")
	os.WriteFile(userFile, []byte("kept"), 0600)
	before := regexp.MustCompile(`write list = [^\r\n]*`).ReplaceAll(a.Config, []byte("write list = "))
	if bytes.Equal(before, a.Config) {
		t.Fatal("fixture")
	}
	os.WriteFile(m.conf, before, 0600)
	plan, e := m.planRestore(a)
	if e != nil {
		t.Fatal(e)
	}
	s := Server{m: m}
	if e = s.applyPlan(plan); e != nil {
		t.Fatal(e)
	}
	data, e := m.snapshot()
	if e != nil || !bytes.Equal(data, a.Config) {
		t.Fatal("restore")
	}
	e = s.withRollback(data, before, func() error { return os.WriteFile(m.conf, before, 0600) }, func() error { return fmt.Errorf("unhealthy") })
	if e == nil || !strings.Contains(e.Error(), "отменены") {
		t.Fatal("rollback", e)
	}
	if cur, _ := m.snapshot(); !bytes.Equal(cur, data) {
		t.Fatal("contents")
	}
	if cur, _ := os.ReadFile(userFile); string(cur) != "kept" {
		t.Fatal("file")
	}
	if _, e = os.Stat(filepath.Join(m.data, "safety", "recovery.key")); e != nil {
		t.Fatal(e)
	}
}
