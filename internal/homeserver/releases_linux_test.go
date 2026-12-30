//go:build linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func mock230(t *testing.T, dir, version string, key ed25519.PrivateKey, body []byte) string {
	t.Helper()
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if body == nil {
		var e error
		body, e = os.ReadFile("/proc/self/exe")
		if e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(dir, nativePanel()), body, 0700); e != nil {
		t.Fatal(e)
	}
	f, e := os.Create(filepath.Join(dir, "source.zip"))
	if e != nil {
		t.Fatal(e)
	}
	w := zip.NewWriter(f)
	for _, n := range []string{"LICENSE", "NOTICE", "internal/homeserver/VERSION", "cmd/homeserver-smb-ui/main.go"} {
		v, e := w.Create(n)
		if e != nil {
			t.Fatal(e)
		}
		fmt.Fprintln(v, version)
	}
	if w.Close() != nil || f.Close() != nil {
		t.Fatal("archive")
	}
	if e = SignRelease(dir, version, "Изменения тестового выпуска", key); e != nil {
		t.Fatal(e)
	}
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

type localFeed func(*http.Request) (*http.Response, error)

func (fn localFeed) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func TestFeed230(t *testing.T) {
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	v := Version()
	dir := t.TempDir()
	pin := mock230(t, dir, v, key, nil)
	old := httpReleases.Transport
	defer func() { httpReleases.Transport = old }()
	var tag = "v" + v
	draft, preview, offline := false, false, false
	httpReleases.Transport = localFeed(func(req *http.Request) (*http.Response, error) {
		if offline {
			return nil, errors.New("OFFLINE")
		}
		payload, e := json.Marshal(map[string]any{"tag_name": tag, "prerelease": preview, "draft": draft})
		if req.URL.Host != "api.github.com" {
			payload, e = os.ReadFile(filepath.Join(dir, filepath.Base(req.URL.Path)))
		}
		if e != nil {
			return nil, e
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(payload)), Header: http.Header{}}, nil
	})
	ctx := context.Background()
	get := func(key string) error {
		_, _, e := latestStable(ctx, "https://api.github.com/repos/example/project/releases/latest", key)
		return e
	}
	expectFail := func(e error, why string) {
		if e == nil {
			t.Fatal(why)
		}
	}
	if e = get(pin); e != nil {
		t.Fatal(e)
	}
	offline = true
	expectFail(get(pin), "offline")
	offline = false
	draft = true
	expectFail(get(pin), "draft")
	draft = false
	preview = true
	expectFail(get(pin), "preview")
	preview = false
	tag = "v" + v + "-rc1"
	expectFail(get(pin), "rc")
	tag = "v9.0.0"
	expectFail(get(pin), "wrong tag")
	tag = "v" + v
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	expectFail(get(base64.StdEncoding.EncodeToString(other.Public().(ed25519.PublicKey))), "wrong publisher")
	if !versionAfter("2.12.0", "2.9.9") || versionAfter("2.2.3", v) || versionAfter(v, v) {
		t.Fatal("numeric version")
	}
	path := filepath.Join(dir, nativePanel())
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	f.Write([]byte("X"))
	f.Close()
	_, e = checkFolder(dir, pin)
	expectFail(e, "changed panel")
	if e = os.Remove(filepath.Join(dir, "release.sig")); e != nil {
		t.Fatal(e)
	}
	expectFail(get(pin), "unsigned")
	root := t.TempDir()
	if e := os.Chmod(root, 0700); e != nil {
		t.Fatal(e)
	}
	stat := Server{m: &Manager{data: root}}
	stat.product.events.init(root)
	stat.event("compatibility", "success", "Проверка", "")
	stat.event("auth", "warning", "Отказ", "")
	for i := 0; i < 257; i++ {
		stat.event("check", "info", "Обнаружен выпуск", "")
	}
	var saved eventStore
	saved.init(root)
	if len(saved.rows) != 256 {
		t.Fatal("log persistence and rotation", len(saved.rows))
	}
	w := httptest.NewRecorder()
	stat.releaseAPI(w, httptest.NewRequest("GET", "/api/updates", nil))
	if w.Code != 403 {
		t.Fatal("permission")
	}
	if stat.updateFlags().Install {
		t.Error("automatic installation disabled")
	}
	t.Log("GITHUB_FIXTURE checks, rotation, ACL OK")
}
func TestUpgradeAndFailure230(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	m, _ := fixture223(t)
	base := t.TempDir()
	if e := os.Chmod(base, 0700); e != nil {
		t.Fatal(e)
	}
	data := m.data
	c := Profile{Data: data, Config: m.conf, Media: m.root, Port: 19074}
	conf, _ := json.Marshal(c)
	if e := atomicPrivate(filepath.Join(data, "profile.json"), conf); e != nil {
		t.Fatal(e)
	}
	original := []byte("existing")
	for _, name := range []string{"saved.json", "tls.bin", "accounts.bin"} {
		os.WriteFile(filepath.Join(data, name), original, 0600)
	}
	userfile := filepath.Join(m.root, "share", "no-touch")
	os.WriteFile(userfile, original, 0600)
	before, _ := m.snapshot()
	root := filepath.Join(base, "active")
	k := mock230(t, root, "2.2.3", key, nil)
	for _, name := range []string{"release.pub", "SHA256SUMS", "SHA256SUMS.sig"} {
		if e := os.Remove(filepath.Join(root, name)); e != nil && !os.IsNotExist(e) {
			t.Fatal(e)
		}
	}
	if e := os.Rename(filepath.Join(root, nativePanel()), filepath.Join(root, "panel")); e != nil {
		t.Fatal(e)
	}
	if e := atomicPrivate(filepath.Join(data, "release.pub"), []byte(k)); e != nil {
		t.Fatal(e)
	}
	fresh := filepath.Join(t.TempDir(), "dist")
	mock230(t, fresh, Version(), key, nil)
	if e := standaloneGuard(base, data, c); e != nil {
		t.Fatal(e)
	}
	for _, step := range []string{"before", "between", "after", "commit"} {
		if e := buildStage(base, data, fresh, true); e != nil {
			t.Fatal(e)
		}
		if step == "between" {
			if e := os.Rename(root, filepath.Join(base, "previous")); e != nil {
				t.Fatal(e)
			}
		}
		if step == "after" || step == "commit" {
			if e := promote(base, data); e != nil {
				t.Fatal(e)
			}
		}
		if step == "commit" {
			if e := os.Remove(filepath.Join(base, "pending")); e != nil {
				t.Fatal(e)
			}
		} else if e := pendingRecovery(base); e != nil {
			t.Fatal(e)
		}
		info, e := checkFolder(root, k)
		if e != nil || step == "commit" && info.Version != Version() || step != "commit" && info.Version != "2.2.3" {
			t.Fatal(step, e, info.Version)
		}
		for _, f := range []string{"saved.json", "tls.bin", "accounts.bin", userfile} {
			if filepath.IsAbs(f) == false {
				f = filepath.Join(data, f)
			}
			raw, e := os.ReadFile(f)
			if e != nil || !bytes.Equal(raw, original) {
				t.Fatal("lost file")
			}
		}
		if after, e := m.snapshot(); e != nil || !bytes.Equal(before, after) {
			t.Fatal("configuration")
		}
	}
	// A trusted but non-starting candidate (truncated after the ELF header)
	// exercises the independent monitor rather than in-process rollback.
	bytesOld, e := os.ReadFile(filepath.Join(root, "panel"))
	if e != nil {
		t.Fatal(e)
	}
	corrupt := filepath.Join(t.TempDir(), "corrupt")
	var major, minor, patch int
	if _, err := fmt.Sscanf(Version(), "%d.%d.%d", &major, &minor, &patch); err != nil {
		t.Fatal(err)
	}
	candidate := fmt.Sprintf("%d.%d.%d", major, minor, patch+1)
	mock230(t, corrupt, candidate, key, bytesOld[:64])
	if e = buildStage(base, data, corrupt, false); e != nil {
		t.Fatal(e)
	}
	if e = promote(base, data); e != nil {
		t.Fatal(e)
	}
	if child, exit, e := liveChild(base, data, c, true); e == nil {
		stopChild(child, exit)
		t.Fatal("broken build started")
	}
	if e = pendingRecovery(base); e != nil {
		t.Fatal(e)
	}
	meta, e := checkFolder(root, k)
	if e != nil || meta.Version != Version() {
		t.Fatal("failed fallback")
	}
	t.Log("linux/"+runtime.GOARCH, "fixture 2.2.3 → "+Version()+" · fallback and 3 interruption points")
}
