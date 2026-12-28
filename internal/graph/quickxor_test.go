package graph

import (
	"encoding/base64"
	"testing"
)

// The expected values come from another program, so that a mistake of ours
// cannot be on both sides.
func TestQuickXor(t *testing.T) {
	tests := []struct{ content, want string }{ // both in base64
		{"", "AAAAAAAAAAAAAAAAAAAAAAAAAAA="},
		{"Sg==", "SgAAAAAAAAAAAAAAAQAAAAAAAAA="},
		{"tbQ=", "taAFAAAAAAAAAAAAAgAAAAAAAAA="},
		{"/aNzzCFPS/A=", "/RjFHJgRgicsAR4ACAAAAAAAAAA="},
		{"g8VtAh+2Kf4k0kY5tzji2i2zmA==", "wDNrgwHWAVukwB8kg4YRcnALHIg="},
		{"T6LYJIfDh81JrAK309H2JMJTXis=", "zBTHrspn3mEcohlJdIUAbjGNaNg="},
		{"DWAAX5/CIfrmErgZa8ot6ZraeSbu", "LR2Z0PjuRYGKQB/mhQAuMrAGZbQ="},
	}
	for _, tt := range tests {
		content, err := base64.StdEncoding.DecodeString(tt.content)
		if err != nil {
			t.Fatal(err)
		}
		for _, chunk := range []int{1, 7, 100} { // it must not matter
			var q QuickXor
			for rest := content; len(rest) > 0; {
				n := min(chunk, len(rest))
				_, _ = q.Write(rest[:n])
				rest = rest[n:]
			}
			if got := q.Sum(); got != tt.want {
				t.Errorf("%d bytes in chunks of %d: Sum() = %s, want %s", len(content), chunk, got, tt.want)
			}
		}
	}
}

func BenchmarkQuickXor(b *testing.B) {
	data := make([]byte, 1<<20)
	b.SetBytes(int64(len(data)))
	var q QuickXor
	for b.Loop() {
		_, _ = q.Write(data)
	}
}
