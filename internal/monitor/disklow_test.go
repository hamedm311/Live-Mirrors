package monitor

import (
	"strings"
	"testing"

	"livemirror/internal/alerts"
)

func TestDiskLowText(t *testing.T) {
	const gib = int64(1) << 30
	total := 16700 * gib // ~16.3 TiB
	free := 422 * gib    // 2.5 %
	cases := []struct {
		r    alerts.DiskLowRule
		want string // "" = no alert; otherwise a substring
	}{
		{alerts.DiskLowRule{FreePercent: 10}, "آستانه 10٪"},
		{alerts.DiskLowRule{FreePercent: 2}, ""},
		{alerts.DiskLowRule{FreeGB: 200}, ""},
		{alerts.DiskLowRule{FreeGB: 500}, "آستانه 500GiB"},
		{alerts.DiskLowRule{FreePercent: 2, FreeGB: 500}, "آستانه 500GiB"},
		{alerts.DiskLowRule{FreePercent: 10, FreeGB: 500}, "10٪ / 500GiB"},
		{alerts.DiskLowRule{}, ""},
	}
	for i, c := range cases {
		got := diskLowText("/mnt/x", free, total, c.r)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("case %d: %q, want %q", i, got, c.want)
		}
	}
}
