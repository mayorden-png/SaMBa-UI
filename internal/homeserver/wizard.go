// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"

	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"

	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func choose(r *bufio.Reader, label, def string) string {
	fmt.Fprintf(os.Stderr, "%s [%s]: ", label, def)
	v, e := r.ReadString('\n')
	if e != nil {
		panic("ввод прерван")
	}
	if v = strings.TrimSpace(v); v == "" {
		return def
	}
	return v
}
func secretLine(r *bufio.Reader, label string) string {
	secureTTY := func(verb string) error { p := exec.Command("stty", verb); p.Stdin = os.Stdin; return p.Run() }
	if secureTTY("-echo") != nil {
		panic("для скрытого ввода требуется терминал stty")
	}
	defer secureTTY("echo")
	v := choose(r, label, "")
	fmt.Fprintln(os.Stderr)
	return v
}
func selfTLS(name string) ([]byte, error) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 124))
	if e != nil {
		return nil, e
	}
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-5 * time.Minute), NotAfter: time.Now().AddDate(1, 0, 0), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, DNSNames: []string{name}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if e != nil {
		return nil, e
	}
	k, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		return nil, e
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k})...), nil
}
func checkPair(data []byte, name string) error {
	pair, e := tls.X509KeyPair(data, data)
	if e != nil {
		return errors.New("неверная пара TLS")
	}
	c, e := x509.ParseCertificate(pair.Certificate[0])
	if e != nil || time.Now().Before(c.NotBefore) || time.Now().After(c.NotAfter) || c.VerifyHostname(name) != nil {
		return errors.New("сертификат просрочен или имя не совпадает")
	}
	return nil
}
func initPrivate(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path, e := filepath.EvalSymlinks(dir)
	st, err := os.Lstat(dir)
	if e != nil || path != dir || err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("нужен закрытый каталог без ссылок")
	}
	return nil
}
func chooseMount(options []string, raw string) (string, error) {
	for i, v := range options {
		if raw == strconv.Itoa(i+1) || raw == v {
			return v, nil
		}
	}
	return "", errors.New("указанный том не найден")
}
func checkFree(ip string, port int) error {
	if port < 1024 || port > 65535 {
		return errors.New("порт вне диапазона 1024–65535")
	}
	l, e := net.Listen("tcp4", net.JoinHostPort(ip, strconv.Itoa(port)))
	if e != nil {
		return errors.New("адрес недоступен или порт занят")
	}
	return l.Close()
}
func setup(dir string, lab bool) error {
	if e := initPrivate(dir); e != nil {
		return e
	}
	profile := filepath.Join(dir, "profile.json")
	if _, e := os.Lstat(profile); !os.IsNotExist(e) {
		return errors.New("установка уже настроена, используйте повторную установку")
	}
	c := Profile{Data: dir}
	reader := bufio.NewReader(os.Stdin)
	if lab {
		c.Port = 18000
		if e := json.NewDecoder(reader).Decode(&c); e != nil {
			return e
		}
		if c.Data != dir || c.HTTPS != "" || c.Name != "" {
			return errors.New("лаборатория доступна только локально")
		}
		token := make([]byte, 28)
		if _, err := rand.Read(token); err != nil {
			return err
		}
		if e := InitAdminAccount(filepath.Join(dir, "admin.json"), "localtest", fmt.Sprintf("%x", token)); e != nil {
			return e
		}
		clear(token)
	} else {
		if !system.Samba || !system.Entware || len(system.Volumes) == 0 {
			return errors.New("проверьте Entware, Samba4 и подключённые тома. См. INSTALL.md")
		}
		fmt.Printf("%s · %s · %s\nТома: %v\nПодсети: %v\nПриложения: %v\n", system.Model, system.OS, system.Architecture, system.Volumes, system.Networks, system.Apps)
		media, e := chooseMount(system.Volumes, choose(reader, "Номер тома данных Samba (нумерация с 1)", "1"))
		if e != nil {
			return e
		}
		c.Media = media
		for _, p := range system.Configs {
			if c.Config == "" {
				c.Config = p
			}
			fmt.Println("Возможная конфигурация Samba:", p)
		}
		c.Config = choose(reader, "Действующий smb.conf, без ссылки", c.Config)
		c.Port, _ = strconv.Atoi(choose(reader, "Локальный порт HTTPS через SSH", "18099"))
		if e = checkFree("127.0.0.1", c.Port); e != nil {
			return e
		}
		c.Name = choose(reader, "Домен HTTPS (пусто — только SSH-туннель)", "")
		if c.Name != "" {
			if !validDomainName(c.Name) {
				return errors.New("неверное имя домена")
			}
			listen := choose(reader, "Частный IPv4 устройства", "")
			port, _ := strconv.Atoi(choose(reader, "Порт HTTPS в домашней сети", "8099"))
			if e = checkFree(listen, port); e != nil {
				return e
			}
			c.HTTPS = net.JoinHostPort(listen, strconv.Itoa(port))
			c.Clients = strings.Split(choose(reader, "Разрешённые клиентские IPv4 или сети через запятую", ""), ",")
			for i, x := range c.Clients {
				c.Clients[i] = strings.TrimSpace(x)
			}
		}
		for _, item := range system.Apps {
			low := strings.ToLower(item)
			if strings.Contains(low, "qbittorrent") && c.QBT == 0 {
				c.QBT, _ = strconv.Atoi(choose(reader, "Локальный порт API qBittorrent, 0 — пропустить", "0"))
			}
			if strings.Contains(low, "torrserver") && c.Torr == 0 {
				c.Torr, _ = strconv.Atoi(choose(reader, "Локальный порт API TorrServer, 0 — пропустить", "0"))
			}
		}
	}
	if c.Port < 1024 || c.Port > 65535 {
		return errors.New("порт вне диапазона")
	}
	dump, _ := json.MarshalIndent(c, "", "  ")
	draft := filepath.Join(dir, "new-profile.json")
	if e := atomicPrivate(draft, dump); e != nil {
		return e
	}
	defer os.Remove(draft)
	if e := LoadProfile(draft, !lab); e != nil {
		return e
	}
	if !lab {
		if _, e := findMasterProfile(); e != nil {
			return e
		}
		if _, e := command("testparm", "-s", c.Config); e != nil {
			return errors.New("проверка Samba отклонена")
		}
		if c.Name != "" {
			mode := choose(reader, "HTTPS: свой PEM (1) или DuckDNS через acme.sh (2)", "1")
			if mode == "2" {
				if !strings.HasSuffix(c.Name, ".duckdns.org") || strings.Count(c.Name, ".") != 2 {
					return errors.New("укажите собственное имя DuckDNS")
				}
				acme := choose(reader, "Путь к установленному acme.sh", "")
				if !filepath.IsAbs(acme) || !exists(acme) {
					return errors.New("установите acme.sh из проверенного источника")
				}
				token := secretLine(reader, "Токен DuckDNS")
				if len(token) < 16 || strings.ContainsAny(token, "\n\r\x00 `$;") {
					return errors.New("проверьте токен")
				}
				if e := duckFirst(dir, c.Name, acme, token); e != nil {
					return e
				}
			} else if mode == "1" {
				input := choose(reader, "PEM-цепочка сертификатов", "")
				key := choose(reader, "Закрытый ключ PEM", "")
				st, e := os.Stat(key)
				if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
					return errors.New("закрытый ключ должен быть приватным")
				}
				chain, e := os.ReadFile(input)
				if e != nil {
					return e
				}
				priv, e := os.ReadFile(key)
				if e != nil {
					return e
				}
				body := append(append(chain, '\n'), priv...)
				if e = checkPair(body, c.Name); e != nil {
					return e
				}
				if e = atomicPrivate(filepath.Join(dir, "private.pem"), body); e != nil {
					return e
				}
			} else {
				return errors.New("неверный выбор HTTPS")
			}
		}
		login := choose(reader, "Имя администратора панели", "")
		password := secretLine(reader, "Пароль (14–256 байт)")
		if e := InitAdminAccount(filepath.Join(dir, "admin.json"), login, password); e != nil {
			return e
		}
	}
	tlsData, err := selfTLS("localhost")
	if err != nil {
		return err
	}
	fmt.Printf("Отпечаток PEM для SSH-доступа: %s\n", digest223(tlsData[:bytes.Index(tlsData, []byte("-----BEGIN PRIVATE KEY-----"))]))
	if err = atomicPrivate(filepath.Join(dir, "ssh.pem"), tlsData); err != nil {
		return err
	}
	return atomicPrivate(profile, dump)
}
func findMasterProfile() (int, error) {
	m := Manager{conf: routerConf, root: media, data: routerData}
	if e := m.checkLayout(); e != nil {
		return 0, e
	}
	return m.master()
}
func runACME(file string, env, args []string) error {
	child := exec.Command(file, args...)
	child.Env = append(os.Environ(), env...)
	child.Stdout = io.Discard
	child.Stderr = io.Discard
	if child.Run() != nil {
		return errors.New("проверка DNS-01 не завершена, проверьте домен, токен и ACME-клиент")
	}
	return nil
}
func duckFirst(dir, domain, tool, token string) error {
	work := filepath.Join(dir, "acme")
	if e := initPrivate(work); e != nil {
		return e
	}
	if err := runACME(tool, []string{"DuckDNS_Token=" + token}, []string{"--config-home", work, "--issue", "--server", "letsencrypt", "--dns", "dns_duckdns", "--dnssleep", "120", "-d", domain, "--keylength", "ec-256"}); err != nil {
		return err
	}
	if err := atomicPrivate(filepath.Join(work, "program"), []byte(tool)); err != nil {
		return err
	}
	return installPEM(dir, domain, tool)
}
func installPEM(dir, domain, tool string) error {
	work := filepath.Join(dir, "acme")
	leaf := filepath.Join(work, "chain.pending")
	priv := filepath.Join(work, "key.pending")
	defer os.Remove(leaf)
	defer os.Remove(priv)
	if e := runACME(tool, nil, []string{"--config-home", work, "--install-cert", "-d", domain, "--ecc", "--key-file", priv, "--fullchain-file", leaf}); e != nil {
		return e
	}
	c, e := os.ReadFile(leaf)
	if e != nil {
		return e
	}
	k, e := os.ReadFile(priv)
	if e != nil {
		return e
	}
	file := append(append(c, '\n'), k...)
	if e = checkPair(file, domain); e != nil {
		return e
	}
	return atomicPrivate(filepath.Join(dir, "private.pem"), file)
}
func (s *Server) renew() {
	if s.m.preview {
		return
	}
	dir := s.m.data
	work := filepath.Join(dir, "acme")
	tool := readLabel(filepath.Join(work, "program"))
	if tool == "" || !filepath.IsAbs(tool) || !exists(tool) {
		return
	}
	for {
		time.Sleep(12 * time.Hour)
		if runACME(tool, nil, []string{"--config-home", work, "--cron"}) != nil || installPEM(dir, ActiveProfile.Name, tool) != nil {
			s.event("system", "error", "Продление HTTPS не подтверждено", "Проверьте DNS-01 и локальный клиент ACME")
		}
	}
}

// Arguments are assembled without shell expansion. Secrets never enter argv.
func serviceArgs(dir, slot string, c Profile, lab bool) []string {
	pemFile := filepath.Join(dir, "ssh.pem")
	args := []string{"-profile", filepath.Join(dir, "profile.json"), "-source-archive", filepath.Join(slot, "source.zip"), "-port", strconv.Itoa(c.Port), "-admin-account", filepath.Join(dir, "admin.json"), "-tls-cert", pemFile, "-tls-key", pemFile}
	if lab {
		return append(args, "-preview", filepath.Dir(c.Config))
	}
	args = append(args, "-router", "-admin-management")
	if c.Name != "" {
		args = append(args, "-admin-dns-name", c.Name, "-admin-tls-bundle", filepath.Join(dir, "private.pem"))
	}
	return args
}
func loadPrivate(dir string) (Profile, error) {
	var c Profile
	if !filepath.IsAbs(dir) || dir == "/" || filepath.Clean(dir) != dir {
		return c, errors.New("ошибка пути профиля")
	}
	raw, e := os.ReadFile(filepath.Join(dir, "profile.json"))
	if e != nil || json.Unmarshal(raw, &c) != nil || c.Data != dir || c.Port < 1024 || c.Port > 65535 {
		return c, errors.New("профиль установки не найден или повреждён")
	}
	if repo := readLabel(filepath.Join(dir, "public-repo")); repo != "" {
		c.Repository = repo
	}
	return c, nil
}
func toolMode(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "-wizard", "-lab-wizard":
		if len(args) != 2 {
			return true, errors.New("укажите каталог состояния")
		}
		return true, setup(args[1], args[0] == "-lab-wizard")
	case "-serve", "-lab-serve":
		if len(args) != 3 {
			return true, errors.New("укажите профиль и каталог сборки")
		}
		c, e := loadPrivate(args[1])
		if e != nil {
			return true, e
		}
		os.Args = append([]string{os.Args[0]}, serviceArgs(args[1], args[2], c, args[0] == "-lab-serve")...)
		return false, nil
	}
	return false, nil
}
