package spec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	deskSnapshot = "desk.snapshot"
	deskHistory  = ".desk.ticks"
	maxTicks     = 90
)

// DeskEnabled reports whether the local adapter has published its opt-in file.
func DeskEnabled(dir string) bool {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return false
	}
	info, err := os.Lstat(filepath.Join(dir, deskSnapshot))
	return err == nil && info.Mode().IsRegular()
}

type deskClock struct {
	Ticks []int64 `json:"ticks"`
	Next  int64   `json:"next"`
}

func readDeskClock(dir string) deskClock {
	empty := deskClock{Ticks: []int64{}}
	data, err := readRegularLimit(filepath.Join(dir, deskHistory), 4096)
	var clock deskClock
	if err != nil || json.Unmarshal(data, &clock) != nil || len(clock.Ticks) == 0 || len(clock.Ticks) > maxTicks {
		return empty
	}
	var last int64
	for i, tick := range clock.Ticks {
		if tick <= 0 || (i > 0 && tick/60 <= last/60) {
			return empty
		}
		last = tick
	}
	if clock.Next <= last {
		return empty
	}
	return clock
}

// RecordDeskTick runs under collect's state lock, never in serve. Keep one
// observation per minute even on a manual retry, and don't fill gaps.
func RecordDeskTick(dir string, at, next int64) error {
	clock := readDeskClock(dir)
	ticks := clock.Ticks
	if n := len(ticks); n > 0 {
		last := ticks[n-1]
		if at <= last {
			return nil // an overlapping collect already saved a newer observation
		}
		if last/60 == at/60 {
			ticks = ticks[:n-1]
		}
	}
	ticks = append(ticks, at)
	if next <= at {
		next = at + 60
	}
	data, err := json.Marshal(deskClock{Ticks: ticks[max(0, len(ticks)-maxTicks):], Next: next})
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(dir, deskHistory), data, 0o644)
}

// LoadDesk only reads the adapter's snapshot and collect's clock. Keep the
// adapter's fields as JSON so even large integer counters round-trip exactly.
func LoadDesk(dir string) map[string]json.RawMessage {
	if !DeskEnabled(dir) {
		return nil
	}
	data, err := readRegularLimit(filepath.Join(dir, deskSnapshot), 1<<20)
	var desk map[string]json.RawMessage
	if err != nil || !utf8.Valid(data) || json.Unmarshal(data, &desk) != nil || desk == nil {
		return nil
	}
	clock := readDeskClock(dir)
	desk["ticks"], _ = json.Marshal(clock.Ticks)
	desk["next"], _ = json.Marshal(clock.Next)
	return desk
}
