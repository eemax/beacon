// Package logbook is beacon's append-only log of runs and events: one JSON object per line,
// each with a seq that increases by one per entry and is never reused (the next seq lives
// in a sidecar file, so pruning old entries can't bring numbers back). Writers on the box
// (collect, exec, event) may run at once: every change holds an exclusive file lock.
package logbook

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eemax/beacon/internal/spec"
)

// Entry is a run or an event (spec.Run, spec.Event): validated, with a Seq to set.
type Entry interface {
	Validate() error
	SetSeq(int64)
}

type Log struct{ Path string }

func (l Log) lock() (func(), error) {
	f, err := os.OpenFile(l.Path+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// nextSeq is the seq the next entry gets: what .seq says, and never at or below a seq the
// log already holds. .seq can lag the log (a crash after the lines, before .seq) or be
// missing, empty or corrupt (a crash while it was written by an older beacon): the log's
// own seqs win then, so a number is never reused and the log never stops on it.
func (l Log) nextSeq() (int64, error) {
	data, err := os.ReadFile(l.Path + ".seq")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	n, perr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || perr != nil || n < 1 {
		// No usable .seq: the whole log says where it got to.
		var last int64
		if err := l.scan(func(h head, _ []byte) bool { last = max(last, h.Seq); return true }); err != nil {
			return 0, err
		}
		return last + 1, nil
	}
	last, err := l.lastSeq()
	if err != nil {
		return 0, err
	}
	return max(n, last+1), nil
}

// tailBytes is how much of the log's end lastSeq reads: the last few entries.
const tailBytes = 64 << 10

// lastSeq is the highest seq among the log's last entries (0 when there's none).
func (l Log) lastSeq() (int64, error) {
	f, err := os.Open(l.Path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	off := max(info.Size()-tailBytes, 0)
	buf := make([]byte, info.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil {
		return 0, err
	}
	var last int64
	for _, line := range bytes.Split(buf, []byte{'\n'}) {
		var h head
		if json.Unmarshal(line, &h) == nil {
			last = max(last, h.Seq)
		}
	}
	return last, nil
}

// endLine ends a line a short write left without its newline (a full disk, a crash), so the
// next entry starts a line of its own: the torn fragment is skipped as one, nothing else.
func endLine(f *os.File) error {
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, info.Size()-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		_, err = f.Write([]byte{'\n'})
	}
	return err
}

// Append validates the entries, gives each the next seq and appends them. Returns the seqs.
func (l Log) Append(entries ...Entry) ([]int64, error) {
	for _, e := range entries {
		if err := e.Validate(); err != nil {
			return nil, err
		}
	}
	unlock, err := l.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return l.appendLocked(entries)
}

// AppendEventsOnce drains a durable batch of generated events, setting Seq
// even for events already written before a retry. Only this path
// checks the retained ids: ordinary runs and notes still append in constant time.
func (l Log) AppendEventsOnce(events []*spec.Event) error {
	wanted := make(map[string]spec.Event, len(events))
	conflict := errors.New("conflicting log event id")
	for _, e := range events {
		if err := e.Validate(); err != nil {
			return err
		}
		copy := *e
		copy.Seq = 0
		if prev, ok := wanted[e.ID]; ok && !reflect.DeepEqual(prev, copy) {
			return conflict
		}
		wanted[e.ID] = copy
	}
	unlock, err := l.lock()
	if err != nil {
		return err
	}
	defer unlock()
	var mismatch bool
	seqs := make(map[string]int64, len(events))
	if err := l.scan(func(h head, line []byte) bool {
		if h.Type == "event" {
			var e spec.Event
			if json.Unmarshal(line, &e) == nil {
				e.Seq = 0
				if pending, ok := wanted[e.ID]; ok {
					if !reflect.DeepEqual(pending, e) {
						mismatch = true
						return false
					}
					seqs[e.ID] = h.Seq
					delete(wanted, e.ID)
				}
			}
		}
		return len(wanted) > 0
	}); err != nil {
		return err
	}
	if mismatch {
		return conflict
	}
	var entries []Entry
	for _, e := range events {
		if _, ok := wanted[e.ID]; ok {
			entries = append(entries, e)
			delete(wanted, e.ID)
		}
	}
	if len(entries) > 0 {
		if _, err := l.appendLocked(entries); err != nil {
			return err
		}
	}
	for _, e := range events {
		if seq, ok := seqs[e.ID]; ok {
			e.Seq = seq
		} else {
			seqs[e.ID] = e.Seq // repeated id in the same batch
		}
	}
	return nil
}

func (l Log) appendLocked(entries []Entry) ([]int64, error) {
	next, err := l.nextSeq()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	seqs := make([]int64, len(entries))
	for i, e := range entries {
		e.SetSeq(next)
		seqs[i] = next
		next++
		line, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := endLine(f); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// The sidecar is written after the lines, atomically: a crash in between leaves it behind
	// the log, and nextSeq reads past it in the log itself.
	return seqs, spec.WriteFileAtomic(l.Path+".seq", []byte(strconv.FormatInt(next, 10)+"\n"), 0o644)
}

type head struct {
	Seq     int64     `json:"seq"`
	Type    string    `json:"type"`
	At      time.Time `json:"at"`
	EndedAt time.Time `json:"ended_at"`
}

func (h head) when() time.Time {
	if h.Type == "run" {
		return h.EndedAt
	}
	return h.At
}

func (l Log) scan(fn func(h head, line []byte) bool) error {
	f, err := os.Open(l.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var h head
		if json.Unmarshal(line, &h) != nil || h.Seq < 1 {
			continue // a torn line from a crash: skip it
		}
		if !fn(h, line) {
			break
		}
	}
	return sc.Err()
}

// Read returns up to limit entries with seq > after, oldest first, as stored, plus the
// first and last seq the log holds now (0, 0 when empty).
func (l Log) Read(after int64, limit int) (entries []json.RawMessage, first, last int64, err error) {
	err = l.scan(func(h head, line []byte) bool {
		if first == 0 {
			first = h.Seq
		}
		last = h.Seq
		if h.Seq > after && len(entries) < limit {
			entries = append(entries, json.RawMessage(append([]byte(nil), line...)))
		}
		return true
	})
	return entries, first, last, err
}

// Prune drops entries older than before, and the oldest beyond keep, rewriting the file
// atomically. Returns how many it dropped.
func (l Log) Prune(before time.Time, keep int) (int, error) {
	unlock, err := l.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	var lines [][]byte
	var whens []time.Time
	if err := l.scan(func(h head, line []byte) bool {
		lines = append(lines, append([]byte(nil), line...))
		whens = append(whens, h.when())
		return true
	}); err != nil {
		return 0, err
	}
	start := 0
	for start < len(lines) && (whens[start].Before(before) || len(lines)-start > keep) {
		start++
	}
	if start == 0 {
		return 0, nil
	}
	var buf bytes.Buffer
	for _, line := range lines[start:] {
		buf.Write(line)
		buf.WriteByte('\n')
	}
	tmp := l.Path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return 0, err
	}
	return start, os.Rename(tmp, l.Path)
}
