package agent

import (
	"testing"
	"time"
)

func TestFailureDelayGrowsAndCaps(t *testing.T) {
	interval := 6 * time.Hour
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{1, 30 * time.Second},
		{2, time.Minute},
		{3, 2 * time.Minute},
		{4, 4 * time.Minute},
		{5, 8 * time.Minute},
		{6, 16 * time.Minute},
		{7, 32 * time.Minute},
		{20, time.Hour},
	}
	for _, tc := range cases {
		if got := failureDelay(tc.failures, interval); got != tc.want {
			t.Errorf("failureDelay(%d) = %s, want %s", tc.failures, got, tc.want)
		}
	}
}

func TestFailureDelayRespectsShortInterval(t *testing.T) {
	if got := failureDelay(10, 10*time.Second); got != 10*time.Second {
		t.Fatalf("failureDelay with short interval = %s, want 10s", got)
	}
}
