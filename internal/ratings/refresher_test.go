package ratings

import (
	"testing"
	"time"
)

func TestChanged(t *testing.T) {
	cases := []struct {
		stored, fresh string
		want          bool
	}{
		{"10", "10.0", false},
		{"10.0", "10", false},
		{"10", "7.4", true},
		{"10", "", false},
		{"10", "abc", false},
		{"", "6.1", true},
	}
	for _, c := range cases {
		if got := changed(c.stored, c.fresh); got != c.want {
			t.Errorf("changed(%q, %q) = %v, want %v", c.stored, c.fresh, got, c.want)
		}
	}
}

func TestNextRun(t *testing.T) {
	loc := time.FixedZone("test", 3*3600)
	before := time.Date(2026, 10, 24, 3, 59, 0, 0, loc)
	if got := nextRun(before); !got.Equal(time.Date(2026, 10, 24, runAt, 0, 0, 0, loc)) {
		t.Errorf("nextRun before %d:00 = %v, want same day", runAt, got)
	}
	after := time.Date(2026, 10, 24, runAt, 0, 0, 0, loc)
	if got := nextRun(after); !got.Equal(time.Date(2026, 10, 25, runAt, 0, 0, 0, loc)) {
		t.Errorf("nextRun at %d:00 = %v, want next day", runAt, got)
	}
}
