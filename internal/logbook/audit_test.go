package logbook

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eemax/beacon/internal/spec"
)

func auditRun(id string) *spec.Run {
	at := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	return &spec.Run{Type: "run", Component: "backup", ID: id, StartedAt: at, EndedAt: at, Outcome: spec.Failure}
}

// S3: a write cut short (disk full, a crash) leaves a line without its newline; the next
// Append is glued onto it, the joined line doesn't parse and scan skips it: that run is
// lost for good, and its seq is gone too (the hub sees no gap it can name).
func TestTornLineKeepsNextEntry(t *testing.T) {
	l := Log{Path: filepath.Join(t.TempDir(), "log.jsonl")}
	if _, err := l.Append(auditRun("one")); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(l.Path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"seq":2,"type":"run","compo`) // a short write
	f.Close()
	if _, err := l.Append(auditRun("two")); err != nil {
		t.Fatal(err)
	}
	entries, _, last, _ := l.Read(0, 100)
	if len(entries) != 2 {
		t.Fatalf("after a torn line, the next run is gone: %d entries, last_seq %d", len(entries), last)
	}
}

// S4: .seq is rewritten in place (truncate, then write). A crash in between leaves it
// empty, and from then on every Append fails: no run, event or reboot is logged again.
func TestEmptySeqRecovers(t *testing.T) {
	l := Log{Path: filepath.Join(t.TempDir(), "log.jsonl")}
	l.Append(auditRun("one"))
	os.WriteFile(l.Path+".seq", nil, 0o644) // truncated, not yet written
	if _, err := l.Append(auditRun("two")); err != nil {
		t.Fatalf("an empty .seq stops the log for good: %v", err)
	}
}

// A crash after the lines and before .seq leaves .seq behind the log: the next Append must
// not reuse the seq already in the log. A missing .seq beside a log recovers the same way.
func TestLaggingSeqNeverReuses(t *testing.T) {
	l := Log{Path: filepath.Join(t.TempDir(), "log.jsonl")}
	l.Append(auditRun("one"), auditRun("two"))
	os.WriteFile(l.Path+".seq", []byte("2\n"), 0o644) // written before the second line's seq
	seqs, err := l.Append(auditRun("three"))
	if err != nil || seqs[0] != 3 {
		t.Fatalf("after a lagging .seq: seqs %v, %v; want [3]", seqs, err)
	}
	os.Remove(l.Path + ".seq")
	if seqs, err := l.Append(auditRun("four")); err != nil || seqs[0] != 4 {
		t.Fatalf("after a lost .seq: seqs %v, %v; want [4]", seqs, err)
	}
	entries, _, last, _ := l.Read(0, 100)
	if len(entries) != 4 || last != 4 {
		t.Fatalf("%d entries, last %d", len(entries), last)
	}
}
