package workspacesync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// fakeHost holds the profile in memory and the files on disk.
type fakeHost struct {
	hostapi.Base
	saved     []byte
	imported  []byte
	syncOff   bool
	asked     []string
	writeFail bool
}

func (h *fakeHost) PolicyCheck(capability string, _ map[string]any) (bool, string) {
	h.asked = append(h.asked, capability)
	if h.syncOff {
		return false, "此机器的管理员已停用工作区同步"
	}
	return true, ""
}
func (h *fakeHost) ExportConnections() ([]byte, error) {
	if len(h.saved) == 0 {
		return nil, errors.New("nothing saved")
	}
	return h.saved, nil
}
func (h *fakeHost) ImportConnections(data []byte) (int, error) {
	h.imported = append([]byte(nil), data...)
	var list []json.RawMessage
	_ = json.Unmarshal(data, &list)
	return len(list), nil
}
func (h *fakeHost) WriteExternalFile(path string, data []byte) error {
	if h.writeFail {
		return errors.New("disk full")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
func (h *fakeHost) ReadExternalFile(path string) ([]byte, error) { return os.ReadFile(path) }

const twoConnections = `[{"ID":"a","Name":"prod","Type":"postgresql","Host":"db","Password":"s3cret"},{"ID":"b","Name":"local","Type":"sqlite"}]`

func TestRoundTripThroughTheSharedFolder(t *testing.T) {
	// One machine writes, the other reads: two hosts, one folder, same passphrase.
	folder := t.TempDir()
	writer := &fakeHost{saved: []byte(twoConnections)}
	if _, err := New(writer).Run(context.Background(), "export", map[string]any{"folder": folder, "passphrase": "open sesame"}); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(folder, fileName))
	if err != nil {
		t.Fatal(err)
	}
	// The file holds the password, so it must not be readable in clear text.
	if len(blob) == 0 || contains(string(blob), "s3cret") || contains(string(blob), "prod") {
		t.Errorf("the shared file leaks the profile: %q", blob)
	}

	reader := &fakeHost{}
	chunk, err := New(reader).Run(context.Background(), "import", map[string]any{"folder": folder, "passphrase": "open sesame"})
	if err != nil {
		t.Fatal(err)
	}
	if chunk.Rows[0][0] != 2 {
		t.Errorf("imported %v connections, want 2", chunk.Rows[0][0])
	}
	if !contains(string(reader.imported), "s3cret") {
		t.Error("the connections did not arrive whole")
	}
}

func TestAWrongPassphraseOrATamperedFileDoesNotOpen(t *testing.T) {
	folder := t.TempDir()
	New(&fakeHost{saved: []byte(twoConnections)}).Run(context.Background(), "export", map[string]any{"folder": folder, "passphrase": "right"})
	for _, c := range []struct {
		name, pass string
		tamper     func([]byte) []byte
		want       error
	}{
		{"wrong passphrase", "wrong", nil, ErrWrongPass},
		{"bit flipped in the ciphertext", "right", flipLast, ErrWrongPass},
		{"bit flipped in the key salt", "right", flipSalt, ErrWrongPass},
	} {
		path := filepath.Join(folder, fileName)
		blob, _ := os.ReadFile(path)
		if c.tamper != nil {
			if err := os.WriteFile(path, c.tamper(blob), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := New(&fakeHost{}).Run(context.Background(), "import", map[string]any{"folder": folder, "passphrase": c.pass})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	// A file that is not ours is named as such.
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, fileName), []byte("just some text"), 0o600)
	if _, err := New(&fakeHost{}).Run(context.Background(), "import", map[string]any{"folder": other, "passphrase": "x"}); !errors.Is(err, ErrNotOurs) {
		t.Errorf("a foreign file = %v, want ErrNotOurs", err)
	}
}

func TestAnEmptyPassphraseIsRefusedBeforeAnyWork(t *testing.T) {
	h := &fakeHost{saved: []byte(twoConnections)}
	if _, err := New(h).Run(context.Background(), "export", map[string]any{"folder": t.TempDir(), "passphrase": ""}); !errors.Is(err, ErrNoPassphrase) {
		t.Errorf("err = %v, want ErrNoPassphrase", err)
	}
	if _, err := Encrypt([]byte("x"), ""); !errors.Is(err, ErrNoPassphrase) {
		t.Errorf("Encrypt with no passphrase = %v", err)
	}
}

// The administrator's switch is asked before anything is read or written.
func TestASwitchedOffSyncDoesNothing(t *testing.T) {
	h := &fakeHost{syncOff: true, saved: []byte(twoConnections)}
	folder := t.TempDir()
	_, err := New(h).Run(context.Background(), "export", map[string]any{"folder": folder, "passphrase": "p"})
	if err == nil || !contains(err.Error(), "管理员") {
		t.Errorf("err = %v, want the administrator's denial", err)
	}
	if h.asked[0] != "sync" {
		t.Errorf("asked policies for %v, want sync", h.asked)
	}
	if _, err := os.Stat(filepath.Join(folder, fileName)); !os.IsNotExist(err) {
		t.Error("a file was written although sync is switched off")
	}
}

func TestBadInputIsRefused(t *testing.T) {
	s := New(&fakeHost{})
	if _, err := s.Run(context.Background(), "export", map[string]any{"passphrase": "p"}); err == nil {
		t.Error("no folder must be refused")
	}
	if _, err := s.Run(context.Background(), "bogus", map[string]any{}); err == nil {
		t.Error("an unknown action must be refused")
	}
	// A write that fails is reported, not swallowed into a success row.
	h := &fakeHost{saved: []byte(twoConnections), writeFail: true}
	if _, err := New(h).Run(context.Background(), "export", map[string]any{"folder": t.TempDir(), "passphrase": "p"}); err == nil {
		t.Error("a failed write was reported as success")
	}
}

func flipLast(b []byte) []byte { b[len(b)-1] ^= 1; return b }

// flipSalt changes a byte of the key salt: still one of our files, but no
// longer the one that was sealed.
func flipSalt(b []byte) []byte { b[len(magic)+1] ^= 1; return b }

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
