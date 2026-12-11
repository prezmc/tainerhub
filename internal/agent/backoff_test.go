package agent

import (
	"testing"
	"time"
)

// Reconnect waits are spread over [d/2, d], not all the same.
func TestReconnectJitter(t *testing.T) {
	for _, d := range []time.Duration{time.Second, 8 * time.Second, time.Minute} {
		seen := map[time.Duration]bool{}
		for i := 0; i < 200; i++ {
			w := jitter(d)
			if w < d/2 || w > d {
				t.Fatalf("jitter(%v) = %v, want within [%v, %v]", d, w, d/2, d)
			}
			seen[w] = true
		}
		if len(seen) < 10 {
			t.Errorf("jitter(%v) gave only %d distinct waits", d, len(seen))
		}
	}
	if jitter(0) != 0 {
		t.Error("jitter(0) != 0")
	}
}
