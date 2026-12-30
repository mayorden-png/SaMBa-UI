// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const Product = "HomeServer — SaMBa UI"
const releaseFormat = 1
const maxPanel = 40 << 20
const maxSource = 30 << 20
const maxMeta = 64 << 10

type releaseItem struct {
	SHA256 string
	Size   int64
}
type Publication struct {
	Product, Version string
	Format           int
	OS               string
	Minimum          string
	Changes          string
	Assets           map[string]releaseItem
}

func architecture() string  { return runtime.GOARCH }
func nativePanel() string   { return "panel-linux-" + architecture() }
func targetFiles() []string { return []string{nativePanel(), "source.zip"} }
func describeFile(path string, cap int64) (releaseItem, error) {
	var item releaseItem
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > cap {
		return item, errors.New("нет файла или размер вне допустимого диапазона")
	}
	fd, e := os.Open(path)
	if e != nil {
		return item, e
	}
	defer fd.Close()
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(fd, cap+1))
	if e != nil || n != st.Size() {
		return item, errors.New("изменился размер файла")
	}
	return releaseItem{fmt.Sprintf("%x", h.Sum(nil)), n}, nil
}
func encodedKey(key string) (ed25519.PublicKey, error) {
	raw, e := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(key))
	if e != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("нужен доверенный открытый ключ Ed25519")
	}
	return ed25519.PublicKey(raw), nil
}
func verifyPublication(raw, signature []byte, key string) (Publication, error) {
	var rel Publication
	pub, e := encodedKey(key)
	if e != nil {
		return rel, e
	}
	if len(raw) > maxMeta || len(signature) != ed25519.SignatureSize || !ed25519.Verify(pub, raw, signature) {
		return rel, errors.New("подпись выпуска отклонена")
	}
	if e = json.Unmarshal(raw, &rel); e != nil || rel.Product != Product || !stableVersion(rel.Version) || !stableVersion(rel.Minimum) || rel.Format != releaseFormat || rel.OS != "linux" || versionAfter(rel.Minimum, Version()) || len(rel.Changes) > 12000 {
		return rel, errors.New("проверка формата или совместимости не пройдена")
	}
	for _, name := range targetFiles() {
		item := rel.Assets[name]
		if len(item.SHA256) != 64 || item.Size <= 0 || item.Size > maxPanel || name == "source.zip" && item.Size > maxSource {
			return rel, errors.New("неподходящая архитектура или размер")
		}
	}
	return rel, nil
}
func checkSource(path, version string) error {
	z, e := zip.OpenReader(path)
	if e != nil {
		return e
	}
	defer z.Close()
	required := map[string]bool{"LICENSE": false, "NOTICE": false, "internal/homeserver/VERSION": false, "cmd/homeserver-smb-ui/main.go": false}
	for _, f := range z.File {
		if !filepath.IsLocal(f.Name) || strings.Contains(f.Name, "\\") || f.Mode()&os.ModeSymlink != 0 {
			return invalidArchive
		}
		if _, ok := required[f.Name]; ok {
			required[f.Name] = true
		}
		if f.Name == "internal/homeserver/VERSION" {
			r, e := f.Open()
			if e != nil {
				return e
			}
			raw, e := io.ReadAll(io.LimitReader(r, 64))
			r.Close()
			if e != nil || strings.TrimSpace(string(raw)) != version {
				return errors.New("версия исходников не совпадает")
			}
		}
	}
	for _, ok := range required {
		if !ok {
			return errors.New("неполный архив исходников AGPL")
		}
	}
	return nil
}
func checkFolder(dir, key string) (Publication, error) {
	raw, e := os.ReadFile(filepath.Join(dir, "release.json"))
	if e != nil {
		return Publication{}, e
	}
	sig, e := os.ReadFile(filepath.Join(dir, "release.sig"))
	if e != nil {
		return Publication{}, e
	}
	rel, e := verifyPublication(raw, sig, key)
	if e != nil {
		return rel, e
	}
	for _, name := range targetFiles() {
		path := filepath.Join(dir, name)
		if !exists(path) && name == nativePanel() {
			path = filepath.Join(dir, "panel")
		}
		item, e := describeFile(path, maxPanel)
		if e != nil || item != rel.Assets[name] {
			return rel, errors.New("контрольная сумма пакета не совпала")
		}
	}
	if e = checkArchitecture(filepath.Join(dir, nativePanel())); e != nil {
		return rel, e
	}
	return rel, checkSource(filepath.Join(dir, "source.zip"), rel.Version)
}
func checkArchitecture(path string) error {
	if !exists(path) {
		path = filepath.Join(filepath.Dir(path), "panel")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	var h [64]byte
	if _, e = io.ReadFull(f, h[:]); e != nil {
		return e
	}
	id := map[string][4]byte{"amd64": {2, 1, 62, 0}, "arm64": {2, 1, 183, 0}, "arm": {1, 1, 40, 0}, "mipsle": {1, 1, 8, 0}, "mips": {1, 2, 0, 8}}[architecture()]
	if runtime.GOOS != "linux" || id[0] == 0 || string(h[:4]) != "\x7fELF" || [4]byte{h[4], h[5], h[18], h[19]} != id {
		return errors.New("несовместимая архитектура Linux")
	}
	return nil
}
func SignRelease(dir, version, changes string, key ed25519.PrivateKey) error {
	if !stableVersion(version) || len(key) != ed25519.PrivateKeySize {
		return invalidArchive
	}
	rel := Publication{Product: Product, Version: version, Format: releaseFormat, OS: "linux", Minimum: "2.2.3", Changes: changes, Assets: map[string]releaseItem{}}
	for _, n := range []string{"panel-linux-arm64", "panel-linux-amd64", "panel-linux-arm", "panel-linux-mipsle", "panel-linux-mips", "source.zip", "install.sh"} {
		if !exists(filepath.Join(dir, n)) {
			continue
		}
		item, e := describeFile(filepath.Join(dir, n), maxPanel)
		if e != nil {
			return e
		}
		rel.Assets[n] = item
	}
	if e := checkSource(filepath.Join(dir, "source.zip"), version); e != nil {
		return e
	}
	raw, e := json.MarshalIndent(rel, "", "  ")
	if e != nil {
		return e
	}
	for file, body := range map[string][]byte{"release.json": raw, "release.sig": ed25519.Sign(key, raw), "release.pub": []byte(base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) + "\n")} {
		if e = os.WriteFile(filepath.Join(dir, file), body, 0644); e != nil {
			return e
		}
	}
	return nil
}
