// Package workspacesync is the built-in "workspace sync" extension (db-dev's
// encrypted workspace): the saved connections written as one encrypted file
// into a folder the user shares between their machines — a synced folder, a
// USB stick, a network share — and read back on the other side.
//
// The file is sealed with a passphrase the user types each time and that is
// never stored: scrypt derives the key, AES-256-GCM encrypts. It carries the
// connections' passwords, so anything that can read the folder still needs the
// passphrase to open it.
package workspacesync

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ben-guanzhi/host-sdk/extension"
	"golang.org/x/crypto/scrypt"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/workspace-sync.json).
const (
	ID           = "com.bengz.ext.workspace-sync"
	EntrypointID = "workspace-sync"
	fileName     = "connections.tpsync"
)

// magic tells a reader this is one of our files, and which format.
var magic = []byte("TPSYNC1\n")

// Errors a user can act on.
var (
	ErrNoPassphrase = errors.New("需要口令：它用来加密文件，每次同步时输入，不会被保存")
	ErrWrongPass    = errors.New("解密失败：口令不对，或文件已损坏")
	ErrNotOurs      = errors.New("这不是本程序的工作区同步文件")
)

// scrypt parameters: the cost is deliberately noticeable (well under a second
// on a laptop) so a stolen file cannot be brute-forced cheaply.
const (
	saltLen  = 16
	nonceLen = 12
	keyLen   = 32
	n, r, p  = 32768, 8, 1
)

// bundle is the plaintext inside the file.
type bundle struct {
	ExportedAt  string          `json:"exportedAt"`
	Connections json.RawMessage `json:"connections"`
}

// Syncer is the extension object.
type Syncer struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Syncer { return &Syncer{host: host} }

// Actions implements extension.SQLAction.
func (s *Syncer) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{
		{ID: "export", Title: "导出到同步目录"},
		{ID: "import", Title: "从同步目录导入"},
	}
}

// Run implements extension.SQLAction. Both take a folder and a passphrase.
func (s *Syncer) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	// The administrator may have switched sync off for this machine.
	if allowed, reason := s.host.PolicyCheck("sync", nil); !allowed {
		return extension.Chunk{}, fmt.Errorf("%s", reason)
	}
	folder := strings.TrimSpace(str(args["folder"]))
	pass := str(args["passphrase"])
	if folder == "" {
		return extension.Chunk{}, fmt.Errorf("需要同步目录")
	}
	if pass == "" {
		return extension.Chunk{}, ErrNoPassphrase
	}
	path := filepath.Join(folder, fileName)
	switch action {
	case "export":
		return s.export(path, pass)
	case "import":
		return s.importFrom(ctx, path, pass)
	}
	return extension.Chunk{}, fmt.Errorf("workspace sync: unknown action %q", action)
}

func (s *Syncer) export(path, pass string) (extension.Chunk, error) {
	conns, err := s.host.ExportConnections()
	if err != nil {
		return extension.Chunk{}, err
	}
	plain, err := json.Marshal(bundle{ExportedAt: time.Now().Format(time.RFC3339), Connections: conns})
	if err != nil {
		return extension.Chunk{}, err
	}
	blob, err := Encrypt(plain, pass)
	if err != nil {
		return extension.Chunk{}, err
	}
	if err := s.host.WriteExternalFile(path, blob); err != nil {
		return extension.Chunk{}, err
	}
	return extension.Chunk{Columns: []string{"file", "bytes"}, Rows: [][]any{{path, len(blob)}}}, nil
}

func (s *Syncer) importFrom(ctx context.Context, path, pass string) (extension.Chunk, error) {
	blob, err := s.host.ReadExternalFile(path)
	if err != nil {
		return extension.Chunk{}, fmt.Errorf("读取同步文件: %w", err)
	}
	plain, err := Decrypt(blob, pass)
	if err != nil {
		return extension.Chunk{}, err
	}
	var b bundle
	if err := json.Unmarshal(plain, &b); err != nil || len(b.Connections) == 0 {
		return extension.Chunk{}, fmt.Errorf("同步文件内容无法识别")
	}
	n, err := s.host.ImportConnections(b.Connections)
	if err != nil {
		return extension.Chunk{}, err
	}
	return extension.Chunk{Columns: []string{"imported", "exportedAt"}, Rows: [][]any{{n, b.ExportedAt}}}, nil
}

// Encrypt seals plain under pass. Layout: magic || salt(16) || nonce(12) ||
// ciphertext+tag — the scheme db-dev used, with a header so a wrong file is
// named as such rather than reported as a wrong passphrase.
func Encrypt(plain []byte, pass string) ([]byte, error) {
	if pass == "" {
		return nil, ErrNoPassphrase
	}
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	gcm, err := gcmFor(pass, salt)
	if err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plain, magic)
	out := make([]byte, 0, len(magic)+saltLen+nonceLen+len(ct))
	out = append(out, magic...)
	out = append(out, salt...)
	out = append(out, nonce...)
	return append(out, ct...), nil
}

// Decrypt opens what Encrypt sealed. The header is authenticated data: a file
// edited after sealing, or not one of ours, fails to open.
func Decrypt(blob []byte, pass string) ([]byte, error) {
	if pass == "" {
		return nil, ErrNoPassphrase
	}
	if len(blob) < len(magic) || string(blob[:len(magic)]) != string(magic) {
		return nil, ErrNotOurs
	}
	blob = blob[len(magic):]
	if len(blob) < saltLen+nonceLen {
		return nil, ErrWrongPass
	}
	salt, nonce, ct := blob[:saltLen], blob[saltLen:saltLen+nonceLen], blob[saltLen+nonceLen:]
	gcm, err := gcmFor(pass, salt)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ct, magic)
	if err != nil {
		return nil, ErrWrongPass
	}
	return plain, nil
}

func gcmFor(pass string, salt []byte) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(pass), salt, n, r, p, keyLen)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
