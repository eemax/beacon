package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eemax/beacon/internal/logbook"
	"github.com/eemax/beacon/internal/spec"
	"github.com/eemax/beacon/internal/systemd"
)

// fakeSystemd stands in for a box's systemd: units by name (a missing one is ErrNoUnit, as
// systemctl's LoadState=not-found), no timers, and one journal for every invocation.
func fakeSystemd(t *testing.T, units map[string]systemd.Unit, journalText string) {
	t.Helper()
	saved := []any{systemdSupported, showUnit, listTimers, journal}
	systemdSupported = true
	showUnit = func(name string) (systemd.Unit, error) {
		u, ok := units[name]
		if !ok {
			return systemd.Unit{Name: name, LoadState: "not-found"}, fmt.Errorf("%s: %w", name, systemd.ErrNoUnit)
		}
		u.Name = name
		return u, nil
	}
	listTimers = func() ([]systemd.Timer, error) { return nil, nil }
	journal = func(string, int) string { return journalText }
	t.Cleanup(func() {
		systemdSupported = saved[0].(bool)
		showUnit = saved[1].(func(string) (systemd.Unit, error))
		listTimers = saved[2].(func() ([]systemd.Timer, error))
		journal = saved[3].(func(string, int) string)
	})
}

func writeDef(t *testing.T, cfg Config, id, doc string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cfg.Definitions, id+".json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
}

func logged(t *testing.T, cfg Config) []spec.Run {
	t.Helper()
	entries, _, _, err := logbook.Log{Path: cfg.Log}.Read(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var runs []spec.Run
	for _, e := range entries {
		var r spec.Run
		if json.Unmarshal(e, &r) == nil && r.Type == "run" {
			runs = append(runs, r)
		}
	}
	return runs
}

// S8: a unit the definition names that no longer exists fails its active check; it isn't
// only a note.
func TestMissingUnitFails(t *testing.T) {
	cfg := config(t)
	fakeSystemd(t, map[string]systemd.Unit{
		"web.service": {Type: "simple", InvocationID: "w1", ActiveState: "active", Memory: -1},
	}, "")
	writeDef(t, cfg, "app", `{"id":"app","systemd":{"units":["web.service","worker.service"]}}`)
	if _, err := Run(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	c, _, _ := spec.LoadComponent(cfg.Components, "app")
	var got []string
	for _, k := range c.Checks {
		got = append(got, fmt.Sprintf("%s{%s}=%s %s", k.Name, k.Labels["unit"], k.Status, k.Detail))
	}
	want := []string{"active{web}=ok ", "active{worker}=fail no such unit"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("checks %q, want %q", got, want)
	}
	if !strings.Contains(c.Summary, "worker no such unit") {
		t.Errorf("summary %q doesn't say the unit is gone", c.Summary)
	}
}

// S7: a oneshot whose ExecStartPre fails has no main start (systemd resets it as the unit
// starts: service_start's exec_status_reset, systemd ≥ v252 at least): it's logged as a
// failed run from leaving inactive to failing, with its journal (secrets masked), once.
// While it's still in ExecStartPre, it's running.
func TestFailedStartPreIsLogged(t *testing.T) {
	cfg := config(t)
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	units := map[string]systemd.Unit{
		"backup.service": {Type: "oneshot", InvocationID: "inv1", ActiveState: "activating", SubState: "start-pre", Result: "success", InactiveExit: t0},
	}
	fakeSystemd(t, units, "mount: password=hunter2 refused\nbackup.service: Control process exited, code=exited, status=1/FAILURE")
	writeDef(t, cfg, "backup", `{"id":"backup","systemd":{"units":["backup.service"]}}`)

	Run(context.Background(), cfg)
	c, _, _ := spec.LoadComponent(cfg.Components, "backup")
	if c.Running == nil || c.Running.ID != "inv1" || !c.Running.StartedAt.Equal(t0) {
		t.Fatalf("in ExecStartPre: running %+v, want inv1 since %s", c.Running, t0)
	}

	units["backup.service"] = systemd.Unit{Type: "oneshot", InvocationID: "inv1", ActiveState: "failed", Result: "exit-code", InactiveExit: t0, InactiveEnter: t0.Add(5 * time.Second)}
	Run(context.Background(), cfg)
	Run(context.Background(), cfg) // seen: not logged twice
	runs := logged(t, cfg)
	if len(runs) != 1 {
		t.Fatalf("%d runs logged, want 1: %+v", len(runs), runs)
	}
	r := runs[0]
	if r.ID != "inv1" || r.Outcome != spec.Failure || !r.StartedAt.Equal(t0) || !r.EndedAt.Equal(t0.Add(5*time.Second)) || r.ExitCode != nil {
		t.Fatalf("run %+v", r)
	}
	if strings.Contains(r.Error, "hunter2") || !strings.Contains(r.Error, "status=1/FAILURE") {
		t.Fatalf("error %q: want the journal, its password masked", r.Error)
	}
}

func TestDeskCollectTimes(t *testing.T) {
	cfg := config(t)
	fakeSystemd(t, nil, "")
	listTimers = func() ([]systemd.Timer, error) {
		return []systemd.Timer{
			{Unit: "other.timer", Next: time.Unix(130, 0)},
			{Unit: "beacon-collect.timer", Next: time.Unix(180, 0)},
		}, nil
	}
	collectAt := func(sec int64) {
		t.Helper()
		cfg.Now = func() time.Time { return time.Unix(sec, 0) }
		if r, err := Run(context.Background(), cfg); err != nil || r.Failed != 0 {
			t.Fatalf("collect: %+v %v", r, err)
		}
	}
	collectAt(60)
	if _, err := os.Lstat(filepath.Join(cfg.Components, ".desk.ticks")); !os.IsNotExist(err) {
		t.Fatal("recorded before opt-in")
	}
	if err := os.WriteFile(filepath.Join(cfg.Components, "desk.snapshot"), []byte(`{"at":120}`), 0o644); err != nil {
		t.Fatal(err)
	}
	collectAt(121)
	collectAt(126) // manual retry within the same UTC minute
	if desk := spec.LoadDesk(cfg.Components); string(desk["ticks"]) != "[126]" || string(desk["next"]) != "180" {
		t.Fatalf("observed timer: %s", desk)
	}
	listTimers = func() ([]systemd.Timer, error) { return nil, nil }
	collectAt(303) // two missed minutes, no timer to consult
	if desk := spec.LoadDesk(cfg.Components); string(desk["ticks"]) != "[126,303]" || string(desk["next"]) != "363" {
		t.Fatalf("timer estimate: %s", desk)
	}
}
