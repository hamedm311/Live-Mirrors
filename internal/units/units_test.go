package units

import (
	"testing"
	"time"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"0": 0, "1024": 1024, "512K": 512 << 10, "500M": 500 << 20, "2G": 2 << 30,
		"1.5g": 3 << 29, "2GiB": 2 << 30, "10MB": 10 << 20} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("%q -> %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "x", "-1", "1Q"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{24 * time.Hour: "24h", 90 * time.Minute: "1h30m", 10 * time.Minute: "10m", 45 * time.Second: "45s", 0: "0"} {
		if got := FormatDuration(d); got != want {
			t.Errorf("%v -> %q", d, got)
		}
	}
}
