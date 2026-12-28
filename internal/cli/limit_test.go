package cli

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/lamelapablo/syncline/internal/config"
)

type fakeSettings struct {
	config config.Config
	err    error
}

func (f *fakeSettings) Load() (config.Config, error) { return f.config, f.err }

func (f *fakeSettings) Save(c config.Config) error {
	f.config = c
	return f.err
}

func TestLimit(t *testing.T) {
	const used = 3 << 30
	tests := []struct {
		name       string
		args       []string
		limit      int64
		err        error
		wantLimit  int64
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "show", limit: 10 << 30, wantLimit: 10 << 30,
			wantStdout: "Downloaded files take up 3.0 GB. The limit is 10.0 GB.\n"},
		{name: "show none", wantStdout: "Downloaded files take up 3.0 GB. There is no limit.\n"},
		{name: "set", args: []string{"20GB"}, limit: 10 << 30, wantLimit: 20 << 30,
			wantStdout: "Downloaded files take up 3.0 GB. The limit is now 20.0 GB.\n"},
		{name: "set in two words", args: []string{"1.5", "gb"}, wantLimit: 3 << 29,
			wantStdout: "Downloaded files take up 3.0 GB. The limit is now 1.5 GB.\n" +
				"Within a minute or so, those used longest ago will be only on OneDrive, except what is always kept.\n"},
		{name: "remove", args: []string{"none"}, limit: 10 << 30,
			wantStdout: "Downloaded files take up 3.0 GB. There is no limit now.\n"},
		{name: "not a size", args: []string{"lots"}, limit: 5, wantLimit: 5, wantCode: ExitUsage,
			wantStderr: "limit: say a size such as 20GB or 500MB, or none\n"},
		{name: "failure", args: []string{"1GB"}, err: errors.New("disk full"), wantCode: ExitError,
			wantStderr: "limit: disk full\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			settings := &fakeSettings{config: config.Config{CacheLimit: tt.limit}, err: tt.err}
			app := &App{Stdout: &stdout, Stderr: &stderr, Settings: settings,
				CacheUsed: func() (int64, error) { return used, nil }}
			if code := app.Run(context.Background(), append([]string{"limit"}, tt.args...)); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if tt.err == nil && settings.config.CacheLimit != tt.wantLimit {
				t.Errorf("limit = %d, want %d", settings.config.CacheLimit, tt.wantLimit)
			}
			if stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
				t.Errorf("stdout =\n%s\nstderr = %s\nwant\n%s\n%s", &stdout, &stderr, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}

func TestParseSize(t *testing.T) {
	for text, want := range map[string]int64{
		"1KB": 1 << 10, "500 MB": 500 << 20, "2g": 2 << 30, "0.5TB": 1 << 39, "1GiB": 1 << 30,
		// Without a unit it is unclear: 20 bytes, or 20 GB?
		"20": 0, "": 0, "GB": 0, "-1GB": 0, "0GB": 0, "1XB": 0, "NaNGB": 0, "InfGB": 0, "99999999TB": 0, "0.0001KB": 0,
	} {
		if got, ok := parseSize(text); got != want || ok != (want > 0) {
			t.Errorf("parseSize(%q) = %d, %v; want %d", text, got, ok, want)
		}
	}
}
