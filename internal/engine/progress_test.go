package engine

import (
	"sync"
	"testing"
	"time"
)

func TestProgressThrottle(t *testing.T) {
	now := time.Unix(1000, 0)
	tr := ProgressThrottle{
		Interval: 100 * time.Millisecond,
		Now:      func() time.Time { return now },
	}

	// First update emits immediately with 50% and empty speed.
	s, ok := tr.Update("download", "a.bin", 500, 1000)
	if !ok || s.Percent != 50 || s.SpeedStr != "" || s.Done {
		t.Fatalf("first update = (%+v, %v)", s, ok)
	}

	// Within interval and not done -> throttled.
	now = now.Add(50 * time.Millisecond)
	if _, ok := tr.Update("download", "a.bin", 600, 1000); ok {
		t.Fatal("expected throttled update within interval")
	}

	// After interval -> emits with computed speed.
	now = now.Add(150 * time.Millisecond) // total dt = 200ms
	s, ok = tr.Update("download", "a.bin", 700, 1000)
	if !ok || s.Percent != 70 || s.SpeedStr == "" {
		t.Fatalf("post-interval update = (%+v, %v)", s, ok)
	}

	// Completion bypasses throttle and clamps percent to 100.
	now = now.Add(10 * time.Millisecond)
	s, ok = tr.Update("download", "a.bin", 1200, 1000)
	if !ok || !s.Done || s.Percent != 100 {
		t.Fatalf("done update = (%+v, %v)", s, ok)
	}

	// Different phase/label resets speed and emits immediately.
	s, ok = tr.Update("upload", "a.bin", 100, 1000)
	if !ok || s.SpeedStr != "" || s.Percent != 10 {
		t.Fatalf("new key update = (%+v, %v)", s, ok)
	}

	// Reset allows immediate re-emit for same key.
	tr.Reset()
	if _, ok := tr.Update("upload", "a.bin", 100, 1000); !ok {
		t.Fatal("expected emit after Reset")
	}
}

func TestProgressThrottle_Concurrent(t *testing.T) {
	var tr ProgressThrottle
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := int64(0); j < 50; j++ {
				tr.Update("upload", "file.bin", j*10, 500)
			}
		}(i)
	}
	wg.Wait()
}
