package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFile(t *testing.T) {
	f := File{Path: filepath.Join(t.TempDir(), "syncline", "config.json")}
	if got, err := f.Load(); err != nil || got != (Config{CacheLimit: DefaultCacheLimit}) {
		t.Errorf("Load() without a file = %+v, %v; want the defaults", got, err)
	}
	for _, want := range []Config{{CacheLimit: 5 << 30}, {CacheLimit: 0}} { // 0 is no limit, not the default
		if err := f.Save(want); err != nil {
			t.Fatal(err)
		}
		if got, err := f.Load(); err != nil || got != want {
			t.Errorf("Load() = %+v, %v; want %+v", got, err, want)
		}
	}
	if entries, err := os.ReadDir(filepath.Dir(f.Path)); err != nil || len(entries) != 1 {
		t.Errorf("config folder = %v, %v; want one file", entries, err)
	}

	for _, tt := range []struct {
		content string
		want    int64
		wantErr bool
	}{
		{`{}`, DefaultCacheLimit, false},
		{`{"cacheLimit": -1}`, 0, true},
		{`{"cacheLimit":`, 0, true},
	} {
		if err := os.WriteFile(f.Path, []byte(tt.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := f.Load(); (err != nil) != tt.wantErr || got.CacheLimit != tt.want {
			t.Errorf("Load() of %s = %+v, %v; want %d, error %v", tt.content, got, err, tt.want, tt.wantErr)
		}
	}
}
