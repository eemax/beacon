package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eemax/beacon/internal/logbook"
	"github.com/eemax/beacon/internal/spec"
	"github.com/eemax/beacon/internal/statefile"
)

// Assert the complete schema 3 wire shape, not just the absence of one secret.
func checkEdges(t *testing.T, cfg Config, want ...string) []spec.Event {
	t.Helper()
	titles := map[string]string{
		"definition_invalid": "Definition invalid", "definition_recovered": "Definition recovered",
		"state_adapter_failed": "State adapter failed", "state_adapter_recovered": "State adapter recovered",
		"run_adapter_failed": "Run adapter failed", "run_adapter_recovered": "Run adapter recovered",
	}
	entries, _, _, err := (logbook.Log{Path: cfg.Log}).Read(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var events []spec.Event
	var got []string
	ids := map[string]bool{}
	for i, line := range entries {
		var e spec.Event
		if err := json.Unmarshal(line, &e); err != nil || strings.Contains(string(line), "PRIVATE") {
			t.Fatalf("bad log entry: %s (%v)", line, err)
		}
		if e.Type == "run" {
			continue
		}
		if err := spec.Decode(line, &e); err != nil || e.Validate() != nil || e.Kind != "note" ||
			e.Title != titles[e.Detail] || e.Seq != int64(i+1) || e.Actor != nil || e.Links != nil ||
			len(e.ID) != 24 || ids[e.ID] || e.At.Location() != time.UTC {
			t.Fatalf("unexpected adapter event: %s (%v)", line, err)
		}
		ids[e.ID] = true
		got = append(got, e.Component+":"+e.Detail)
		events = append(events, e)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("adapter edges = %v, want %v", got, want)
	}
	return events
}

func TestAdapterEdgesIndependentAndPrivate(t *testing.T) {
	cfg := config(t)
	now := time.Now().UTC().Truncate(time.Second)
	step := func() {
		t.Helper()
		cfg.Now = func() time.Time { return now }
		res, err := Run(context.Background(), cfg)
		if err != nil || res.Failed != 0 || strings.Contains(strings.Join(res.Lines, " "), "PRIVATE") {
			t.Fatalf("collect: %+v %v", res, err)
		}
		now = now.Add(time.Minute)
	}
	define(t, cfg, "books", `echo PRIVATE-stderr >&2; exit 1`, nil)
	define(t, cfg, "other", `echo '{"status":"fail","summary":"PRIVATE-app"}'`, nil)
	step()
	checkReportingSeq(t, cfg, "books", 1)
	define(t, cfg, "books", `echo '{"PRIVATE-output":3}'`, nil)
	step() // a changed diagnostic isn't a new failure
	checkReportingSeq(t, cfg, "books", 1)
	writeDef(t, cfg, "books", `{"id":"books","PRIVATE-field":true}`)
	writeDef(t, cfg, "PRIVATE invalid name", `{}`)
	step()
	step()
	checkReportingSeq(t, cfg, "books", 2)
	define(t, cfg, "books", "exit 4", nil)
	step() // valid definition; still failing state adapter
	checkReportingSeq(t, cfg, "books", 1)
	define(t, cfg, "books", `echo '{"status":"fail","summary":"PRIVATE-app"}'`, nil)
	step()
	step()
	if c := load(t, cfg, "books"); c.Reporting != nil || c.Status != spec.Fail {
		t.Fatalf("app failure and reporting failure confused: %+v", c)
	}
	define(t, cfg, "books", "exit 4", nil)
	step()
	checkReportingSeq(t, cfg, "books", 5)
	checkEdges(t, cfg, "books:state_adapter_failed", "books:definition_invalid",
		"books:definition_recovered", "books:state_adapter_recovered", "books:state_adapter_failed")
}

func checkReportingSeq(t *testing.T, cfg Config, id string, seq int64) *spec.Reporting {
	t.Helper()
	r := load(t, cfg, id).Reporting
	if r == nil || r.Seq != seq {
		t.Fatalf("%s reporting = %+v, want seq %d", id, r, seq)
	}
	return r
}

func TestReportingSeqOutagePredatesUpgrade(t *testing.T) {
	cfg := config(t)
	now := time.Now().UTC().Truncate(time.Second)
	since := now.Add(-3 * time.Hour)
	// Before failure notes: state adapter's last-good file and a broken
	// definition's component already carry the earlier failure times.
	define(t, cfg, "books", "exit 1", nil)
	writeGood(cfg, "books", lastGood{FailingSince: since})
	writeDef(t, cfg, "other", `{"id":"other","bad":true}`)
	if err := os.MkdirAll(cfg.Components, 0755); err != nil {
		t.Fatal(err)
	}
	if err := spec.WriteComponent(cfg.Components, &spec.Component{ID: "other", UpdatedAt: since,
		Reporting: &spec.Reporting{Error: "definition invalid: bad", Since: since}}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		collectAt(t, cfg, now.Add(time.Duration(i)*time.Minute))
		for _, edge := range checkEdges(t, cfg, "other:definition_invalid", "books:state_adapter_failed") {
			rep := checkReportingSeq(t, cfg, edge.Component, edge.Seq)
			if !rep.Since.Equal(since) || !edge.At.Equal(now) {
				t.Fatalf("outage start and first note: %+v %+v", rep, edge)
			}
		}
	}
}

func TestReportingSeqDelayedBatch(t *testing.T) {
	cfg := config(t)
	now := time.Now().UTC().Truncate(time.Second)
	if err := os.Mkdir(cfg.Log+".lock", 0700); err != nil {
		t.Fatal(err)
	}
	// An entire outage and the next failure are waiting to be written.
	define(t, cfg, "books", "exit 1", nil)
	collectAt(t, cfg, now)
	checkReportingSeq(t, cfg, "books", 0)
	define(t, cfg, "books", goodOut, nil)
	collectAt(t, cfg, now.Add(time.Minute))
	define(t, cfg, "books", "exit 2", nil)
	collectAt(t, cfg, now.Add(2*time.Minute))
	checkReportingSeq(t, cfg, "books", 0)
	if err := os.Remove(cfg.Log + ".lock"); err != nil {
		t.Fatal(err)
	}
	// A run, not collect, drains the outbox and adds its own failure note.
	d := &Definition{ID: "books", Run: script(t, cfg.Definitions, "run", "exit 1")}
	run := &spec.Run{Type: "run", ID: "one", Component: "books", StartedAt: now, EndedAt: now, Outcome: spec.Success}
	if err := FinishRun(context.Background(), cfg, d, run); err != nil {
		t.Fatal(err)
	}
	collectAt(t, cfg, now.Add(3*time.Minute))
	events := checkEdges(t, cfg, "books:state_adapter_failed", "books:state_adapter_recovered",
		"books:state_adapter_failed", "books:run_adapter_failed")
	r := checkReportingSeq(t, cfg, "books", events[2].Seq)
	if !r.Since.Equal(now.Add(2 * time.Minute)) {
		t.Fatalf("delayed note changed since: %+v", r)
	}
}

func TestRunEdgesDontDependOnCollectOrRunOutcome(t *testing.T) {
	cfg := config(t)
	now := time.Now().UTC().Truncate(time.Second)
	cfg.Now = func() time.Time { return now }
	adapter := script(t, cfg.Definitions, "PRIVATE-run", "echo PRIVATE-error >&2; exit 1")
	d := &Definition{ID: "books", Run: adapter}
	finish := func(id string, def *Definition) {
		t.Helper()
		run := &spec.Run{Type: "run", ID: id, Component: "books", StartedAt: now, EndedAt: now, Outcome: spec.Failure}
		if err := FinishRun(context.Background(), cfg, def, run); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
	}
	finish("one", d)
	finish("two", d)
	finish("three", nil) // no adapter isn't a recovery
	checkEdges(t, cfg, "books:run_adapter_failed")
	script(t, cfg.Definitions, "PRIVATE-run", `echo '{}'`)
	finish("four", d)
	finish("five", d)
	if runs := logged(t, cfg); len(runs) != 5 {
		t.Fatalf("lost runs: %+v", runs)
	}
	checkEdges(t, cfg, "books:run_adapter_failed", "books:run_adapter_recovered")
}

func TestAdapterEventsSurviveBlockedLog(t *testing.T) {
	cfg := config(t)
	now := time.Now().UTC().Truncate(time.Second)
	cfg.Now = func() time.Time { return now }
	define(t, cfg, "books", "exit 1", nil)
	define(t, cfg, "other", goodOut, nil)
	if err := os.Mkdir(cfg.Log+".lock", 0700); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), cfg)
	if err != nil || res.Failed == 0 || !strings.Contains(fmt.Sprint(res.Lines), "adapter events") {
		t.Fatalf("silent write failure: %+v %v", res, err)
	}
	if load(t, cfg, "books").Reporting == nil || load(t, cfg, "other").Summary != "fine" {
		t.Fatal("blocked log stopped reporting")
	}
	st, err := statefile.Read(cfg.State)
	if err != nil || len(st.AdapterPending) != 1 {
		t.Fatalf("failure not staged: %+v %v", st, err)
	}
	if err := os.Remove(cfg.Log + ".lock"); err != nil {
		t.Fatal(err)
	}
	define(t, cfg, "books", goodOut, nil)
	collectAt(t, cfg, now.Add(time.Minute))
	events := checkEdges(t, cfg, "books:state_adapter_failed", "books:state_adapter_recovered")
	if !events[0].At.Equal(now) || !events[1].At.Equal(now.Add(time.Minute)) || events[0].ID != st.AdapterPending[0].ID {
		t.Fatalf("retried with different time or id: %+v", events)
	}
	// Simulate a crash after appending the failure, before acknowledging it in state.
	if err := statefile.Update(cfg.State, func(s *statefile.State) error {
		s.AdapterPending = st.AdapterPending
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	collectAt(t, cfg, now.Add(2*time.Minute))
	checkEdges(t, cfg, "books:state_adapter_failed", "books:state_adapter_recovered")
	if s, err := statefile.Read(cfg.State); err != nil || len(s.AdapterPending) != 0 {
		t.Fatalf("pending not cleared: %+v %v", s, err)
	}
}
