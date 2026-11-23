package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrNoToken means no token has been saved yet: the user has not signed in.
var ErrNoToken = errors.New("not signed in")

// FileStore keeps a Token in a JSON file that only the current user can read.
type FileStore struct {
	path string
}

// NewFileStore returns a FileStore that reads and writes the file at path.
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// DefaultTokenPath returns where Syncline keeps the token by default:
// $XDG_CONFIG_HOME/syncline/token.json, usually ~/.config/syncline/token.json.
func DefaultTokenPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("finding config directory: %w", err)
	}
	return filepath.Join(dir, "syncline", "token.json"), nil
}

// Load reads the saved token. It returns ErrNoToken if there is none.
func (s *FileStore) Load() (Token, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return Token{}, ErrNoToken
	}
	if err != nil {
		return Token{}, fmt.Errorf("reading token: %w", err)
	}

	var tok Token
	if err := json.Unmarshal(data, &tok); err != nil {
		return Token{}, fmt.Errorf("decoding token %s: %w", s.path, err)
	}
	return tok, nil
}

// Save writes tok, replacing any saved token. The file is written to a
// temporary file first and then renamed, so a crash never leaves a
// half-written token behind.
func (s *FileStore) Save(tok Token) (err error) {
	data, err := json.Marshal(tok)
	if err != nil {
		return fmt.Errorf("encoding token: %w", err)
	}

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating token directory: %w", err)
	}

	// CreateTemp creates the file with mode 0600.
	tmp, err := os.CreateTemp(dir, ".token-*.json")
	if err != nil {
		return fmt.Errorf("creating temporary token file: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name()) // best-effort cleanup; the original error matters more
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close() // already failing; report the write error
		return fmt.Errorf("writing token: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing token: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("saving token: %w", err)
	}
	return nil
}
