// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// The authenticated envelope contains the format marker, KDF salt and AES-GCM
// nonce. An integrity digest of the contents is stored inside the envelope.
const backupFormat = "HomeServer-Samba4-v1\n"
const maxBackup = 16 << 20

type configBackup struct {
	Version string                  `json:"version,omitempty"`
	Created time.Time               `json:"created,omitempty"`
	Config  []byte                  `json:"smb.conf"`
	SHA256  string                  `json:"smb.conf.sha256"`
	Files   map[string]backupMember `json:"files,omitempty"`
}

type backupMember struct {
	Data   []byte `json:"data"`
	SHA256 string `json:"sha256"`
}

var requiredBackupMembers = []string{"passdb.tdb", "S92sambatest", "S99homeserver-smb-ui", "web-accounts.json"}
var routerBackupMembers = []string{"passdb.tdb", "S92sambatest", "S99homeserver-smb-ui-management", "web-accounts.json"}

const backupAccessName = "smb-access.json"

const routerTDBBackup = "/opt/bin/tdbbackup"

// OpenConfigBackup authenticates the envelope and verifies the config digest.
func OpenConfigBackup(blob []byte, password string) ([]byte, error) {
	payload, err := openBackup(blob, password)
	return payload.Config, err
}

func openBackup(blob []byte, password string) (configBackup, error) {
	var payload configBackup
	const saltEnd = len(backupFormat) + 32
	const headerEnd = saltEnd + 12
	if len(blob) <= headerEnd || len(blob) > maxBackup ||
		string(blob[:len(backupFormat)]) != backupFormat || len(password) < 14 || len(password) > 256 {
		return payload, errors.New("некорректный архив или пароль")
	}
	key, err := derivePassword(password, blob[len(backupFormat):saltEnd])
	if err != nil {
		return payload, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return payload, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return payload, err
	}
	clear, err := aead.Open(nil, blob[saltEnd:headerEnd], blob[headerEnd:], blob[:headerEnd])
	if err != nil {
		return payload, errors.New("пароль не принят или архив повреждён")
	}
	if json.Unmarshal(clear, &payload) != nil {
		return configBackup{}, invalidArchive
	}
	return validatePayload(payload)
}
func validatePayload(payload configBackup) (configBackup, error) {
	if payload.Version != "" && (!stableVersion(payload.Version) || versionAfter(payload.Version, Version()) || payload.Created.IsZero()) {
		return configBackup{}, invalidArchive
	}
	if len(payload.Config) == 0 || len(payload.Config) > 1<<20 {
		return configBackup{}, errors.New("содержимое архива повреждено")
	}
	if payload.Version != "" && len(payload.Files) > 0 && payload.Created.Unix() > time.Now().Unix()+86400*365 {
		return configBackup{}, invalidArchive
	}
	sum := sha256.Sum256(payload.Config)
	if payload.SHA256 != hex.EncodeToString(sum[:]) {
		return configBackup{}, errors.New("контрольная сумма smb.conf не совпала")
	}
	if _, err := parse(payload.Config); err != nil {
		return configBackup{}, err
	}
	if payload.Files != nil {
		required := requiredBackupMembers
		if payload.Version != "" {
			required = []string{"passdb.tdb", "web-accounts.json"}
		}
		if _, ok := payload.Files["S99homeserver-smb-ui-management"]; ok && payload.Version == "" {
			required = routerBackupMembers
		}
		if _, ok := payload.Files[backupAccessName]; ok {
			required = append(append([]string(nil), required...), backupAccessName)
		}
		if len(payload.Files) != len(required) {
			return configBackup{}, errors.New("неполный состав архива")
		}
		for _, name := range required {
			member := payload.Files[name]
			hash := sha256.Sum256(member.Data)
			if len(member.Data) == 0 || hex.EncodeToString(hash[:]) != member.SHA256 {
				return configBackup{}, errors.New("повреждён или отсутствует файл " + name)
			}
		}
		if member, ok := payload.Files[backupAccessName]; ok {
			if _, err := parseAccessBackup(member.Data); err != nil {
				return configBackup{}, err
			}
		}
	}
	return payload, nil
}

// ExtractBackup stages verified files in a new private directory. It never
// replaces an existing file or executes the archived startup scripts.
func ExtractBackup(blob []byte, password, directory string) error {
	payload, err := openBackup(blob, password)
	if err != nil {
		return err
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	files := map[string][]byte{"smb.conf": payload.Config}
	for name, member := range payload.Files {
		files[name] = member.Data
	}
	var created []string
	for name, data := range files {
		file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			created = append(created, name)
			if name == "S92sambatest" || name == "S99homeserver-smb-ui" || name == "S99homeserver-smb-ui-management" {
				err = file.Chmod(0700)
			}
		}
		if err == nil {
			err = writeFile(file, data)
		} else if file != nil {
			_ = file.Close()
		}
		if err != nil {
			for _, name := range created {
				_ = root.Remove(name)
			}
			return err
		}
	}
	return nil
}

func encryptBackup(raw []byte, password string) ([]byte, error) {
	if len(password) < 14 || len(password) > 256 {
		return nil, errors.New("пароль копии должен содержать от 14 до 256 байт")
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := derivePassword(password, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	header := append([]byte(backupFormat), salt...)
	header = append(header, nonce...)
	return append(header, aead.Seal(nil, nonce, raw, header)...), nil
}

func (s *Server) downloadBackup(w http.ResponseWriter, r *http.Request) {
	finished := false
	defer func() {
		if !finished {
			s.event("backup", "error", "Копия не создана", "Проверьте параметры, место и доступность файлов")
		}
	}()
	if s.web == nil || !s.m.preview && !s.adminManagement {
		http.Error(w, "резервное копирование доступно администратору", http.StatusForbidden)
		return
	}
	var req struct {
		Password string
		Plain    bool
		Full     bool
	}
	if err := decode(r, &req); err != nil {
		answer(w, nil, err)
		return
	}
	if !req.Plain && (len(req.Password) < 14 || len(req.Password) > 256) {
		answer(w, nil, errors.New("пароль архива должен содержать от 14 до 256 байт"))
		return
	}
	select {
	case s.web.workers <- struct{}{}:
		defer func() { <-s.web.workers }()
	default:
		http.Error(w, "повторите позже", http.StatusTooManyRequests)
		return
	}
	s.fileWrites.Lock()
	s.m.mu.Lock()
	var raw []byte
	err := s.m.checkRightsReady()
	if err == nil {
		raw, err = s.m.snapshot()
	}
	var files map[string]backupMember
	if err == nil && req.Full {
		if s.m.preview {
			files, err = s.fullBackupMembers()
		} else {
			files, err = s.routerFullBackup(r.Context(), raw)
		}
	}
	s.m.mu.Unlock()
	s.fileWrites.Unlock()
	if err != nil {
		answer(w, nil, err)
		return
	}
	sum := sha256.Sum256(raw)
	backup := configBackup{Version: Version(), Created: time.Now(), Config: raw, SHA256: hex.EncodeToString(sum[:]), Files: files}
	filename := archiveName(backup.Created, req.Plain)
	var data []byte
	if req.Plain {
		data, err = packTar(backup)
		if err == nil {
			_, err = readTar(data)
		}
	} else {
		data, err = sealAndVerify(backup, req.Password)
	}
	if err != nil {
		s.event("backup", "error", "Ошибка подготовки архива", "Ошибка формирования или контрольной проверки")
		answer(w, nil, err)
		return
	}

	encryptedSum := sha256.Sum256(data)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Backup-SHA256", hex.EncodeToString(encryptedSum[:]))
	s.event("backup", "success", "Создана копия · "+filename, "")
	_, writeErr := w.Write(data)
	finished = writeErr == nil
}

func (s *Server) fullBackupAvailable() bool {
	if s.m.preview {
		info, err := os.Stat(filepath.Join(s.m.data, "backup-input"))
		return err == nil && info.IsDir()
	}
	info, err := os.Stat(routerTDBBackup)
	return s.adminManagement && err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func (s *Server) routerFullBackup(ctx context.Context, config []byte) (map[string]backupMember, error) {
	if !s.fullBackupAvailable() {
		return nil, errors.New("для согласованного снимка базы Samba требуется /opt/bin/tdbbackup")
	}
	snapshot, err := snapshotPassdb(ctx)
	if err != nil {
		return nil, err
	}
	defer os.Remove(snapshot)
	sources := map[string]string{
		"passdb.tdb": snapshot,
	}
	members := make(map[string]backupMember, len(routerBackupMembers)+1)
	for name, path := range sources {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 2<<20 {
			return nil, errors.New("не найден подходящий файл снимка " + name)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(raw)
		members[name] = backupMember{Data: raw, SHA256: hex.EncodeToString(hash[:])}
	}
	access, err := s.m.backupAccess(ctx, config)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(access)
	members[backupAccessName] = backupMember{Data: access, SHA256: hex.EncodeToString(hash[:])}
	return s.includeWebAccounts(members)
}

func snapshotPassdb(ctx context.Context) (string, error) {
	database := filepath.Join(routerRun, "private", "passdb.tdb")
	if info, err := os.Lstat(database); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("база Samba недоступна")
	}
	token := make([]byte, 12)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	suffix := ".panel-" + hex.EncodeToString(token)
	snapshot := database + suffix
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, routerTDBBackup, "-s", suffix, database).Run(); err != nil {
		_ = os.Remove(snapshot)
		return "", errors.New("не удалось снять согласованную копию базы Samba")
	}
	if err := exec.CommandContext(ctx, routerTDBBackup, "-v", snapshot).Run(); err != nil {
		_ = os.Remove(snapshot)
		return "", errors.New("снимок базы Samba не прошёл проверку")
	}
	return snapshot, nil
}

// The laboratory input contains a stopped or externally consistent copy of
// the Samba database and startup scripts. Never read a live TDB by copying it.
func (s *Server) fullBackupMembers() (map[string]backupMember, error) {
	dir := filepath.Join(s.m.data, "backup-input")
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return nil, errors.New("нужен каталог panel/backup-input со снимком Samba")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.New("не удалось открыть снимок Samba")
	}
	defer root.Close()
	members := make(map[string]backupMember)
	for _, name := range requiredBackupMembers[:3] {
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("не найден обычный файл снимка " + name)
		}
		f, err := root.Open(name)
		if err != nil {
			return nil, errors.New("не удалось открыть файл снимка " + name)
		}
		raw, readErr := io.ReadAll(io.LimitReader(f, (2<<20)+1))
		_ = f.Close()
		if readErr != nil || len(raw) == 0 || len(raw) > 2<<20 {
			return nil, errors.New("недопустимый размер файла " + name)
		}
		hash := sha256.Sum256(raw)
		members[name] = backupMember{Data: raw, SHA256: hex.EncodeToString(hash[:])}
	}
	return s.includeWebAccounts(members)
}

func (s *Server) includeWebAccounts(members map[string]backupMember) (map[string]backupMember, error) {
	s.web.lock.Lock()
	accounts, err := json.Marshal(s.web.credentials)
	s.web.lock.Unlock()
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(accounts)
	members["web-accounts.json"] = backupMember{Data: accounts, SHA256: hex.EncodeToString(hash[:])}
	return members, nil
}
