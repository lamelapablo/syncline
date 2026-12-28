// Package config stores the user's settings.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// DefaultCacheLimit is the limit until the user chooses another.
const DefaultCacheLimit = 10 << 30 // 10 GB

// Config is the user's settings.
type Config struct {
	// CacheLimit is how many bytes downloaded files may take up. 0 is no
	// limit.
	CacheLimit int64 `json:"cacheLimit"`
}

// File keeps a Config in a JSON file.
type File struct {
	Path string
}

// DefaultPath returns $XDG_CONFIG_HOME/syncline/config.json, usually
// ~/.config/syncline/config.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("finding config directory: %w", err)
	}
	return filepath.Join(dir, "syncline", "config.json"), nil
}

// Load reads the settings. What the file does not say, or all of it if there
// is no file, has its default.
func (f File) Load() (Config, error) {
	data, err := os.ReadFile(f.Path)
	c := Config{CacheLimit: DefaultCacheLimit} // Unmarshal changes only what is there
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("reading settings: %w", err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("reading settings from %s: %w", f.Path, err)
	}
	if c.CacheLimit < 0 {
		return Config{}, fmt.Errorf("reading settings from %s: negative cacheLimit", f.Path)
	}
	return c, nil
}

// Save writes the settings. The running service may read them at any time, so
// they are written to another file first, which then takes the name.
func (f File) Save(c Config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("saving settings: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return fmt.Errorf("saving settings: %w", err)
	}
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("saving settings: %w", err)
	}
	if err := os.Rename(tmp, f.Path); err != nil {
		return fmt.Errorf("saving settings: %w", err)
	}
	return nil
}
