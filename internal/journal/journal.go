// Package journal remembers which references were already used, so that the same
// order is never registered twice. It stores no names or addresses.
package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	Running = "running" // started; if the program died, the outcome is unclear
	Created = "created"
	Unknown = "unknown"
)

type Entry struct {
	Reference string    `json:"reference"`
	Status    string    `json:"status" enum:"journal_status"`
	Barcode   string    `json:"barcode,omitempty"`
	Post      string    `json:"post_reference,omitempty"`
	Time      time.Time `json:"time"`
}

func path(dir, ref string) string {
	h := sha256.Sum256([]byte(ref))
	return filepath.Join(dir, hex.EncodeToString(h[:16])+".json")
}

// Claim reserves a reference. If it is taken, the existing entry is returned.
// The exclusive create also stops two programs running at the same time.
func Claim(dir, ref string) (*Entry, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path(dir, ref), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		e := &Entry{Reference: ref, Status: Unknown}
		if b, err := os.ReadFile(path(dir, ref)); err == nil {
			json.Unmarshal(b, e)
		}
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.NewEncoder(f).Encode(Entry{Reference: ref, Status: Running, Time: time.Now()})
	return nil, errors.Join(err, f.Close())
}

// Lookup returns the entry for a reference without reserving it, or nil if it is free.
func Lookup(dir, ref string) (*Entry, error) {
	b, err := os.ReadFile(path(dir, ref))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e := &Entry{Reference: ref, Status: Unknown}
	json.Unmarshal(b, e)
	return e, nil
}

func Save(dir string, e Entry) error {
	e.Time = time.Now()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	tmp := path(dir, e.Reference) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path(dir, e.Reference))
}

// Release frees a reference when it is certain that nothing was created.
func Release(dir, ref string) error { return os.Remove(path(dir, ref)) }
