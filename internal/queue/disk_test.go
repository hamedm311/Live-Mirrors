package queue

import "testing"

func TestReserveFor(t *testing.T) {
	const G, T = int64(1) << 30, int64(1) << 40
	d := DiskConfig{MinFree: 2 * G, MinFreePercent: 5, MaxReserve: 100 * G}
	for _, c := range []struct{ total, want int64 }{
		{20 * G, 2 * G},     // small disk: min_free wins
		{1 * T, 1 * T / 20}, // 5% of 1 TiB = 51 GiB
		{16 * T, 100 * G},   // 5% would be 819 GiB: capped
	} {
		if got := reserveFor(c.total, d); got != c.want {
			t.Errorf("total %d: got %d, want %d", c.total, got, c.want)
		}
	}
	d.MaxReserve = 0 // no cap
	if got := reserveFor(16*T, d); got != 16*T/20 {
		t.Errorf("uncapped: %d", got)
	}
}
