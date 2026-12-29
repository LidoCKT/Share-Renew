package engine

import (
	"sync"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
)

// DefaultProgressInterval is the minimum interval between non-terminal progress updates
// for the same phase/label pair.
const DefaultProgressInterval = 120 * time.Millisecond

// ProgressSnapshot holds throttled transfer progress metrics ready for display.
type ProgressSnapshot struct {
	Phase    string
	Label    string
	Current  int64
	Total    int64
	Percent  float64
	SpeedStr string
	Done     bool
}

// ProgressThrottle throttles byte-level progress updates and computes percentage and speed.
// It is safe for concurrent use.
type ProgressThrottle struct {
	Interval time.Duration
	Now      func() time.Time // optional clock override for tests

	mu        sync.Mutex
	lastKey   string
	lastBytes int64
	lastAt    time.Time
	speedStr  string
}

// Update records a progress event and returns the snapshot with emit=true when it
// should be rendered to the user.
func (t *ProgressThrottle) Update(phase, label string, current, total int64) (ProgressSnapshot, bool) {
	nowFn := t.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	interval := t.Interval
	if interval <= 0 {
		interval = DefaultProgressInterval
	}

	now := nowFn()
	key := phase + "|" + label
	done := total > 0 && current >= total

	t.mu.Lock()
	if key == t.lastKey && !done && now.Sub(t.lastAt) < interval {
		t.mu.Unlock()
		return ProgressSnapshot{}, false
	}
	if key == t.lastKey && !t.lastAt.IsZero() {
		dt := now.Sub(t.lastAt).Seconds()
		if dt >= interval.Seconds() && current >= t.lastBytes {
			bps := float64(current-t.lastBytes) / dt
			t.speedStr = httpclient.BytesToSizeStr(int64(bps)) + "/s"
		}
	} else {
		t.speedStr = ""
	}
	t.lastKey = key
	t.lastBytes = current
	t.lastAt = now
	spd := t.speedStr
	t.mu.Unlock()

	pct := 0.0
	if total > 0 {
		pct = float64(current) / float64(total) * 100
		if pct > 100 {
			pct = 100
		}
	}

	return ProgressSnapshot{
		Phase:    phase,
		Label:    label,
		Current:  current,
		Total:    total,
		Percent:  pct,
		SpeedStr: spd,
		Done:     done,
	}, true
}

// Reset clears throttle state so the next update is always emitted immediately.
func (t *ProgressThrottle) Reset() {
	t.mu.Lock()
	t.lastKey = ""
	t.lastBytes = 0
	t.lastAt = time.Time{}
	t.speedStr = ""
	t.mu.Unlock()
}
