// SPDX-License-Identifier: AGPL-3.0-or-later
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"homeserver.local/samba-ui/internal/homeserver"
)

func main() {
	if ok, e := homeserver.Operation(os.Args[1:]); e != nil {
		log.Fatal(e)
	} else if ok {
		return
	}
	initKey := flag.String("init-key", "", "сгенерировать ключ оператора и записать его хеш в новый файл")
	keyFile := flag.String("key-file", "", "защищённый файл хеша ключа оператора")
	source := flag.String("source-archive", "", "архив исходников AGPL этой сборки")
	preview := flag.String("preview", "", "каталог лабораторной копии")
	router := flag.Bool("router", false, "явно подключиться к существующей Samba4 на роутер")
	syncMediaGroups := flag.Bool("sync-media-groups", false, "применить раздельные группы записи для ресурсов SMB на MEDIA")
	write := flag.Bool("enable-writes", false, "явно разрешить операции записи в режиме роутер")
	adminManage := flag.Bool("admin-management", false, "рабочий режим управления через HTTPS и SSH")
	adminDNS := flag.String("admin-dns-name", "", "имя HTTPS для подключения по имени")
	adminBundle := flag.String("admin-tls-bundle", "", "PEM-цепочка и закрытый ключ отдельного HTTPS")
	mediaTrial := flag.Bool("media-folder-test", false, "разрешить только отдельное испытание PanelMediaTest")
	audit := flag.Bool("audit-copy", false, "проверить smb.conf из stdin без записи")
	port := flag.Int("port", 8099, "порт на 127.0.0.1")
	initAccounts := flag.String("init-web-accounts", "", "новый файл учётных записей, JSON пользователей из stdin")
	accounts := flag.String("web-accounts", "", "файл учётных записей HTTPS")
	initAdmin := flag.String("init-admin-account", "", "новый файл администратора, JSON с одной парой логин/пароль из stdin")
	adminAccount := flag.String("admin-account", "", "отдельная учётная запись администратора панели HTTPS")
	cert := flag.String("tls-cert", "", "сертификат HTTPS в PEM")
	tlsKey := flag.String("tls-key", "", "закрытый ключ HTTPS в PEM")
	clientCA := flag.String("viewer-client-ca", "", "CA клиентских сертификатов для HTTPS только в режиме просмотра")
	privateHTTP := flag.Bool("private-http-viewer", false, "HTTP только для просмотра с разрешённых адресов LAN и WireGuard")
	bind := flag.String("bind", "127.0.0.1", "IPv4-адрес панели")
	clients := flag.String("allowed-clients", "127.0.0.1", "точные IPv4-адреса клиентов через запятую")
	verifyBackup := flag.String("verify-backup", "", "проверить скачанную копию, пароль из stdin")
	extractBackup := flag.String("extract-to", "", "распаковать проверенную копию в новый каталог")
	restoreAccess := flag.String("restore-access-copy", "", "восстановить права на автономной копии etc и MEDIA во временном каталоге Linux")
	probeRename := flag.String("probe-media-rename", "", "проверить атомарное переименование во временной папке указанного тома")
	probeStreams := flag.String("probe-media-streams", "", "проверить потоки SMB во временной папке указанного тома")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "HomeServer — SaMBa UI — based on keenetic-smb-ui by tommilevs")
		fmt.Fprintln(os.Stderr, "https://github.com/tommilevs/keenetic-smb-ui · AGPL-3.0-or-later")
		flag.PrintDefaults()
	}
	profile := flag.String("profile", "", "профиль установки")
	if len(os.Args) > 1 && homeserver.Utility(os.Args[1:]) {
		return
	}
	flag.Parse()
	if err := homeserver.LoadProfile(*profile, *router); err != nil {
		log.Fatal(err)
	}
	if *probeStreams != "" {
		if err := homeserver.ProbeMediaStreams(*probeStreams); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *probeRename != "" {
		if err := homeserver.ProbeMediaRename(*probeRename); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *restoreAccess != "" && (*verifyBackup == "" || *extractBackup != "" || *router || *syncMediaGroups) {
		log.Fatal("для -restore-access-copy укажите только -verify-backup и путь автономной копии")
	}
	if *syncMediaGroups {
		if !*router || *preview != "" {
			log.Fatal("синхронизация групп требует -router")
		}
		manager, err := homeserver.NewManager("", true)
		if err == nil {
			err = manager.SyncMediaGroups()
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("Группы записи SMB синхронизированы.")
		return
	}
	if *extractBackup != "" && *verifyBackup == "" {
		log.Fatal("для -extract-to укажите -verify-backup")
	}
	if *verifyBackup != "" {
		file, err := os.Open(*verifyBackup)
		if err != nil {
			log.Fatal(err)
		}
		blob, err := io.ReadAll(io.LimitReader(file, (16<<20)+1))
		_ = file.Close()
		if err != nil {
			log.Fatal(err)
		}
		password, err := io.ReadAll(io.LimitReader(os.Stdin, 259))
		if err != nil || len(password) == 259 {
			log.Fatal("некорректный пароль копии")
		}
		secret := strings.TrimRight(string(password), "\r\n")
		if *restoreAccess != "" {
			if err := homeserver.RestoreBackupAccess(blob, secret, *restoreAccess); err != nil {
				log.Fatal(err)
			}
			fmt.Println("Права записаны на автономную копию.")
			return
		}
		if *extractBackup != "" {
			if err := homeserver.ExtractBackup(blob, secret, *extractBackup); err != nil {
				log.Fatal(err)
			}
			fmt.Println("Проверенные файлы записаны в новый каталог.")
			return
		}
		if _, err := homeserver.OpenConfigBackup(blob, secret); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Архив аутентифицирован, контрольные суммы файлов совпадают.")
		return
	}
	if *initAccounts != "" || *initAdmin != "" {
		if *initAccounts != "" && *initAdmin != "" {
			log.Fatal("укажите только один файл учётных записей")
		}
		var passwords map[string]string
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
		if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &passwords) != nil {
			log.Fatal("ожидается JSON с логинами и паролями")
		}
		if *initAdmin != "" {
			if len(passwords) != 1 {
				log.Fatal("укажите одного администратора панели")
			}
			for user, password := range passwords {
				if err := homeserver.InitAdminAccount(*initAdmin, user, password); err != nil {
					log.Fatal(err)
				}
			}
			return
		}
		if err := homeserver.InitWebAccounts(*initAccounts, passwords); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *audit {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		if err == nil {
			err = homeserver.AuditCopy(raw)
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("Проверен синтаксис копии smb.conf.")
		return
	}
	if *initKey != "" {
		key, err := homeserver.InitKey(*initKey)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Пользователь: operator\nОднократный вывод ключа: %s\n", key)
		return
	}
	accountMode := *accounts != "" || *adminAccount != ""
	https := accountMode || *cert != "" || *tlsKey != "" || *clientCA != ""
	certificateMode := *clientCA != ""
	if *port < 1024 || *port > 65535 ||
		(https && (accountMode == certificateMode || *cert == "" || *tlsKey == "" || *keyFile != "")) ||
		(*adminAccount != "" && (*accounts != "" || (*router && (*bind != "127.0.0.1" || *write)))) ||
		(*mediaTrial && (!*router || *adminAccount == "" || *write)) ||
		(*adminManage && (!*router || *adminAccount == "" || *write || *mediaTrial)) ||
		((*adminDNS != "" || *adminBundle != "") && (!*adminManage || *adminDNS == "" || *adminBundle == "")) ||
		(certificateMode && *write) ||
		(*privateHTTP && (!*router || https || *keyFile != "" || *write)) ||
		(!https && !*privateHTTP && (*keyFile == "" || *bind != "127.0.0.1")) {
		log.Fatal("укажите файл ключа и допустимый непривилегированный порт")
	}
	if *router && *source == "" {
		log.Fatal("для режима роутер требуется архив соответствующих исходников")
	}
	manager, err := homeserver.NewManager(*preview, *router)
	if err != nil {
		log.Fatal(err)
	}
	host := fmt.Sprintf("%s:%d", *bind, *port)
	var panel *homeserver.Server
	if *privateHTTP {
		panel, err = homeserver.NewPrivateHTTPViewer(manager, host, strings.Split(*clients, ","))
	} else if certificateMode {
		panel, err = homeserver.NewCertificateViewer(manager, host, strings.Split(*clients, ","))
	} else if *adminAccount != "" {
		panel, err = homeserver.NewTLSAdminServer(manager, host, *adminAccount, strings.Split(*clients, ","))
	} else if https {
		panel, err = homeserver.NewTLSServer(manager, host, *accounts, strings.Split(*clients, ","))
	} else {
		panel, err = homeserver.NewServer(manager, host, *keyFile)
	}
	if err != nil {
		log.Fatal(err)
	}
	if *source != "" {
		if err := panel.SetSourceArchive(*source); err != nil {
			log.Fatal(err)
		}
	}
	if *router && *write {
		panel.EnableWrites()
	}
	if *adminManage {
		if err := panel.EnableAdminManagement(); err != nil {
			log.Fatal(err)
		}
	}
	if *mediaTrial {
		if err := panel.EnableMediaTrial(filepath.Dir(*adminAccount)); err != nil {
			log.Fatal(err)
		}
	}
	panel.StartProduct()
	panel.StartDashboard(context.Background())
	server := http.Server{Addr: host, Handler: panel.HTTP(), ReadHeaderTimeout: 4 * time.Second,
		ReadTimeout: 12 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	if *adminDNS != "" {
		privateHandler, err := panel.PrivateAdminHTTP(*adminDNS)
		if err != nil {
			log.Fatal(err)
		}
		privateAddr := homeserver.PrivateAddress()
		getCert := func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
			data, err := os.ReadFile(*adminBundle)
			if err != nil {
				return nil, err
			}
			defer clear(data)
			cert, err := tls.X509KeyPair(data, data)
			if err != nil {
				return nil, err
			}
			if cert.Leaf == nil {
				cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
				if err != nil {
					return nil, err
				}
			}
			if err := cert.Leaf.VerifyHostname(*adminDNS); err != nil {
				return nil, err
			}
			panel.SetPanelExpiry(cert.Leaf.NotAfter)
			return &cert, nil
		}
		if _, err := getCert(nil); err != nil {
			log.Fatal(err)
		}
		listener, err := net.Listen("tcp4", privateAddr)
		if err != nil {
			log.Fatal(err)
		}
		private := http.Server{Addr: privateAddr, Handler: privateHandler, ReadHeaderTimeout: server.ReadHeaderTimeout,
			ReadTimeout: server.ReadTimeout, WriteTimeout: server.WriteTimeout, IdleTimeout: server.IdleTimeout,
			MaxHeaderBytes: server.MaxHeaderBytes, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: getCert}}
		go func() { log.Fatal(private.ServeTLS(listener, "", "")) }()
	}
	if https {
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		if certificateMode {
			raw, err := os.ReadFile(*clientCA)
			pool := x509.NewCertPool()
			if err != nil || len(raw) > 16384 || !pool.AppendCertsFromPEM(raw) {
				log.Fatal("не удалось загрузить CA клиента")
			}
			server.TLSConfig.ClientAuth = tls.RequireAndVerifyClientCert
			server.TLSConfig.ClientCAs = pool
		}
		log.Printf("HomeServer — SaMBa UI, https://%s", host)
		if !*mediaTrial {
			log.Fatal(server.ListenAndServeTLS(*cert, *tlsKey))
		}
		stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		go func() {
			<-stopping.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			_ = server.Shutdown(ctx)
		}()
		serveErr := server.ListenAndServeTLS(*cert, *tlsKey)
		if err := panel.CleanupMediaTrial(); err != nil {
			log.Fatal(err)
		}
		if !errors.Is(serveErr, http.ErrServerClosed) {
			log.Fatal(serveErr)
		}
		return
	}
	log.Printf("HomeServer — SaMBa UI, http://%s", host)
	log.Fatal(server.ListenAndServe())
}
