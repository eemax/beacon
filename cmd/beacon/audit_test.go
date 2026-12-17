package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eemax/beacon/internal/logbook"
	"github.com/eemax/beacon/internal/spec"
)

func lastRun(t *testing.T, dir string) spec.Run {
	entries, _, _, err := logbook.Log{Path: filepath.Join(dir, "log.jsonl")}.Read(0, 100)
	if err != nil || len(entries) == 0 {
		t.Fatalf("log: %v (%d entries)", err, len(entries))
	}
	var r spec.Run
	json.Unmarshal(entries[len(entries)-1], &r)
	return r
}

// S5: a watchdog that stops a hung job (`timeout 1h beacon exec …`, a unit's
// TimeoutStartSec) sends beacon exec SIGTERM: the run is logged cancelled, a suggestion,
// though the job never did its work. collect calls the same thing in a unit a failure.
func TestExecSIGTERMIsFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEACON_DATA", dir)
	t.Setenv("BEACON_ETC", dir)
	// The job hangs; its watchdog (here the job itself, as $PPID is beacon exec) sends SIGTERM.
	cmdExec([]string{"backup", "--", "sh", "-c", "kill -TERM $PPID; sleep 2"})
	if r := lastRun(t, dir); r.Outcome == spec.Cancelled {
		t.Fatalf("a hung job stopped by its watchdog is logged %q (exit %d): no failure reaches the owner", r.Outcome, *r.ExitCode)
	}
}

// S2: a failed run's error is the command's output tail, served as is.
func TestExecErrorRedacted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEACON_DATA", dir)
	t.Setenv("BEACON_ETC", dir)
	cmdExec([]string{"sync", "--", "sh", "-c", "echo 'connecting to postgres://app:hunter2pw@db/app' >&2; exit 1"})
	if r := lastRun(t, dir); strings.Contains(r.Error, "hunter2pw") {
		t.Fatalf("the served run's error holds the password: %q", r.Error)
	}
}

// S5: a person's Ctrl-C (SIGINT to beacon exec) is still cancelled.
func TestExecSIGINTIsCancelled(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEACON_DATA", dir)
	t.Setenv("BEACON_ETC", dir)
	cmdExec([]string{"backup", "--", "sh", "-c", "kill -INT $PPID; sleep 2"})
	if r := lastRun(t, dir); r.Outcome != spec.Cancelled {
		t.Fatalf("Ctrl-C: logged %q (exit %d), want cancelled", r.Outcome, *r.ExitCode)
	}
}

// S5: --limit stops a hung job and logs it as a failure that says it timed out (exit 124).
func TestExecLimitIsFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEACON_DATA", dir)
	t.Setenv("BEACON_ETC", dir)
	start := time.Now()
	err := cmdExec([]string{"backup", "--limit", "300ms", "--", "sleep", "30"})
	r := lastRun(t, dir)
	if r.Outcome != spec.Failure || *r.ExitCode != 124 || !strings.Contains(r.Error, "timed out after 300ms") || err == nil {
		t.Fatalf("limit: %q exit %d error %q (%v)", r.Outcome, *r.ExitCode, r.Error, err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("took %s: the job wasn't stopped at its limit", time.Since(start))
	}
}

// S5 (review): --limit stops the whole job, not just the script that started it: a
// grandchild holding the output pipe neither survives nor keeps beacon waiting.
func TestExecLimitStopsTheWholeJob(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEACON_DATA", dir)
	t.Setenv("BEACON_ETC", dir)
	marker := filepath.Join(dir, "still-running")
	start := time.Now()
	cmdExec([]string{"backup", "--limit", "300ms", "--", "sh", "-c", "sleep 3; touch " + marker})
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %s: beacon waited on the job's children", took)
	}
	if r := lastRun(t, dir); r.Outcome != spec.Failure || *r.ExitCode != 124 {
		t.Fatalf("logged %q exit %d", r.Outcome, *r.ExitCode)
	}
	time.Sleep(3500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the job's child outlived the limit")
	}
}
