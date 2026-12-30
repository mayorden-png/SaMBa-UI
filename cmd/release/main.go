// SPDX-License-Identifier: AGPL-3.0-or-later
// Private key is accepted via stdin only. A laboratory release uses an
// ephemeral trust root; the private half is never exported.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"flag"
	"fmt"
	"homeserver.local/samba-ui/internal/homeserver"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	dir := flag.String("dir", "", "каталог файлов")
	lab := flag.Bool("lab", false, "одноразовый стендовый ключ, без права публикации")
	flag.Parse()
	if *dir == "" {
		log.Fatal("нужно -dir")
	}
	var key ed25519.PrivateKey
	var err error
	if *lab {
		_, key, err = ed25519.GenerateKey(rand.Reader)
		if err == nil {
			err = os.WriteFile(filepath.Join(*dir, "LAB-ONLY"), []byte("LOCAL TEST PACKAGE. DO NOT PUBLISH.\n"), 0644)
		}
	} else {
		if _, e := os.Lstat(filepath.Join(*dir, "LAB-ONLY")); !os.IsNotExist(e) {
			log.Fatal("нужен чистый каталог")
		}
		input, e := io.ReadAll(io.LimitReader(os.Stdin, 256))
		if e != nil {
			log.Fatal("чтение ключа")
		}
		defer clear(input)
		seed, e := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(input)))
		if e != nil || len(seed) != ed25519.SeedSize {
			log.Fatal("требуется Ed25519 seed через stdin")
		}
		key = ed25519.NewKeyFromSeed(seed)
		clear(seed)
	}
	if err != nil {
		log.Fatal("подготовка подписи")
	}
	defer clear(key)
	history, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		log.Fatal(err)
	}
	notes := strings.SplitN(string(history), "\n## ", 3)
	if len(notes) < 2 || !strings.Contains(notes[1], homeserver.Version()) {
		log.Fatal("проверьте CHANGELOG.md")
	}
	if err = homeserver.SignRelease(*dir, homeserver.Version(), notes[1], key); err != nil {
		log.Fatal(err)
	}
	var sums strings.Builder
	entries, _ := os.ReadDir(*dir)
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || strings.ContainsAny(entry.Name(), "/\\\n\r ") {
			log.Fatal("неожиданный файл")
		}
		if entry.Name() == "SHA256SUMS" || entry.Name() == "SHA256SUMS.sig" {
			continue
		}
		buf, e := os.ReadFile(filepath.Join(*dir, entry.Name()))
		if e != nil {
			log.Fatal(e)
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(buf), entry.Name())
	}
	raw := []byte(sums.String())
	for name, data := range map[string][]byte{"SHA256SUMS": raw, "SHA256SUMS.sig": ed25519.Sign(key, raw)} {
		if err = os.WriteFile(filepath.Join(*dir, name), data, 0644); err != nil {
			log.Fatal(err)
		}
	}
}
