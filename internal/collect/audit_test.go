package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eemax/beacon/internal/spec"
)

// M1: an adapter that prints its maximum of 50 checks pushes the probes' (and services')
// checks past fit's cut: a probe that's down never reaches the hub.
func TestOwnChecksNeverCutForAdapters(t *testing.T) {
	cfg := config(t)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close() // nothing listens: the probe fails
	var checks []string
	for i := 0; i < 50; i++ {
		checks = append(checks, fmt.Sprintf(`{"name":"c%d","status":"ok"}`, i))
	}
	state := script(t, cfg.Definitions, "app.state", `echo '{"status":"ok","checks":[`+strings.Join(checks, ",")+`]}'`)
	def := fmt.Sprintf(`{"id":"app","state":%q,"probes":[{"tcp":%q,"name":"api"}]}`, state, addr)
	os.WriteFile(filepath.Join(cfg.Definitions, "app.json"), []byte(def), 0o644)
	if _, err := Run(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	c, _, err := spec.LoadComponent(cfg.Components, "app")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range c.Checks {
		if k.Name == "reachable" {
			if k.Status != spec.Fail {
				t.Fatalf("reachable: %s", k.Status)
			}
			return
		}
	}
	t.Fatalf("the probe's failing reachable check is gone (%d checks, status %q): the outage is hidden", len(c.Checks), c.Status)
}

// M2: a state adapter that fails for a week keeps serving its week-old "ok" with a fresh
// updated_at: the hub never sees stale state, only a reporting suggestion.
func TestLastGoodExpiresAfterExpectEvery(t *testing.T) {
	cfg := config(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cfg.Now = func() time.Time { return now }
	flag := filepath.Join(t.TempDir(), "broken")
	state := script(t, cfg.Definitions, "books.state",
		`if [ -e `+flag+` ]; then echo "db gone" >&2; exit 1; fi
echo '{"status":"ok","summary":"books balanced","gauges":[{"key":"entries","value":120}],"checks":[{"name":"healthy","status":"ok"}]}'`)
	os.WriteFile(filepath.Join(cfg.Definitions, "books.json"), []byte(fmt.Sprintf(`{"id":"books","state":%q}`, state)), 0o644)
	Run(context.Background(), cfg)
	os.WriteFile(flag, nil, 0o644)
	now = now.Add(7 * 24 * time.Hour)
	Run(context.Background(), cfg)
	c, _, _ := spec.LoadComponent(cfg.Components, "books")
	b, _ := json.Marshal(c)
	t.Logf("served after 7 days of a failing adapter: %s", b)
	if c.Status == spec.OK && c.UpdatedAt.Equal(now) && len(c.Checks) > 0 && c.Checks[0].Status == spec.OK {
		t.Fatalf("7 days later: status %q, check healthy=%s, updated_at %s (now): a week-old ok served as current",
			c.Status, c.Checks[0].Status, c.UpdatedAt.Format(time.RFC3339))
	}
	// Past expect_every: unknown, none of the adapter's parts, reporting saying when it last worked.
	if c.Status != spec.Unknown || c.Summary != "" || len(c.Gauges)+len(c.Checks) != 0 || c.Reporting == nil ||
		c.Reporting.LastGoodAt == nil || !c.Reporting.LastGoodAt.Equal(now.Add(-7*24*time.Hour)) {
		t.Fatalf("after expect_every: %s", b)
	}
}

// M2: within expect_every of its last good output, a failing adapter's output is kept (a
// blip isn't an unknown); one minute past it, it's gone.
func TestLastGoodKeptWithinExpectEvery(t *testing.T) {
	cfg := config(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cfg.Now = func() time.Time { return now }
	flag := filepath.Join(t.TempDir(), "broken")
	state := script(t, cfg.Definitions, "books.state",
		`if [ -e `+flag+` ]; then echo "db locked" >&2; exit 1; fi
echo '{"status":"ok","checks":[{"name":"healthy","status":"ok"}]}'`)
	os.WriteFile(filepath.Join(cfg.Definitions, "books.json"), []byte(fmt.Sprintf(`{"id":"books","state":%q,"expect_every":"15m"}`, state)), 0o644)
	Run(context.Background(), cfg)
	os.WriteFile(flag, nil, 0o644)
	for _, c := range []struct {
		at   time.Duration
		want spec.Status
	}{{time.Minute, spec.OK}, {15 * time.Minute, spec.OK}, {16 * time.Minute, spec.Unknown}} {
		now = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Add(c.at)
		Run(context.Background(), cfg)
		got, _, _ := spec.LoadComponent(cfg.Components, "books")
		if got.Status != c.want || got.Reporting == nil || (c.want == spec.OK) != (len(got.Checks) == 1) {
			t.Fatalf("+%s: %s", c.at, MarshalIndent(got))
		}
	}
}

// M2: a definition removed and added again within expect_every doesn't bring back the old
// adapter's output: removal takes good/ and cache/ with the component.
func TestReaddedDefinitionStartsClean(t *testing.T) {
	cfg := config(t)
	flag := filepath.Join(t.TempDir(), "broken")
	state := script(t, cfg.Definitions, "books.state",
		`if [ -e `+flag+` ]; then exit 1; fi
echo '{"status":"ok","summary":"old"}'`)
	def := []byte(fmt.Sprintf(`{"id":"books","state":%q,"state_every":"1h"}`, state))
	path := filepath.Join(cfg.Definitions, "books.json")
	os.WriteFile(path, def, 0o644)
	Run(context.Background(), cfg)
	os.Remove(path)
	Run(context.Background(), cfg)
	os.WriteFile(flag, nil, 0o644)
	os.WriteFile(path, def, 0o644)
	Run(context.Background(), cfg)
	c, _, _ := spec.LoadComponent(cfg.Components, "books")
	if c.Summary == "old" || c.Status != spec.Unknown || c.Reporting == nil || c.Reporting.LastGoodAt != nil {
		t.Fatalf("re-added: %s", MarshalIndent(c))
	}
}

// S1: the deploy gate passes an adapter that caught its own failure and printed fail
// (vps-hetzner#11): "ok books", nothing about the fail it is about to page on.
func TestGateShowsAdapterVerdict(t *testing.T) {
	dir := t.TempDir()
	state := script(t, dir, "books.state", `echo '{"status":"fail","summary":"couldn'"'"'t read the books"}'`)
	os.WriteFile(filepath.Join(dir, "books.json"), []byte(fmt.Sprintf(`{"id":"books","state":%q}`, state)), 0o644)
	lines, bad := CheckDefinitions(context.Background(), dir, nil, 5*time.Second, false)
	t.Logf("gate: %v bad=%d", lines, bad)
	if bad != 0 || lines[0] != "ok books (status fail: couldn't read the books)" {
		t.Fatalf("gate says %q for an adapter printing status fail: a deploy that breaks the report passes, then pages", lines[0])
	}
	// --strict refuses it, and an unknown; an ok stays ok.
	script(t, dir, "fine.state", `echo '{"status":"ok","summary":"balanced"}'`)
	script(t, dir, "blind.state", `echo '{"status":"unknown"}'`)
	for _, id := range []string{"fine", "blind"} {
		os.WriteFile(filepath.Join(dir, id+".json"), []byte(fmt.Sprintf(`{"id":%q,"state":%q}`, id, filepath.Join(dir, id+".state"))), 0o644)
	}
	lines, bad = CheckDefinitions(context.Background(), dir, nil, 5*time.Second, true)
	want := []string{"BAD blind: state adapter says unknown (--strict)", "BAD books: state adapter says fail: couldn't read the books (--strict)", "ok fine (status ok: balanced)"}
	if bad != 2 || strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("--strict: %q (bad %d)", lines, bad)
	}
}

// S2: reporting.error carries the adapter's stderr as is: a secret in a traceback is served.
func TestReportingErrorRedacted(t *testing.T) {
	cfg := config(t)
	state := script(t, cfg.Definitions, "mail.state", `echo "HTTPError: 401 for url https://api.example.com/v1?api_key=sk_live_SECRET123" >&2; exit 1`)
	os.WriteFile(filepath.Join(cfg.Definitions, "mail.json"), []byte(fmt.Sprintf(`{"id":"mail","state":%q}`, state)), 0o644)
	Run(context.Background(), cfg)
	data, _ := os.ReadFile(filepath.Join(cfg.Components, "mail.json"))
	if strings.Contains(string(data), "sk_live_SECRET123") {
		t.Fatalf("served component holds the key: %s", data)
	}
}

// S6: a definition that turns invalid (a typo in a deploy, a field a newer beacon refuses)
// is treated as removed: its component is deleted, so the app drops off the hub instead of
// showing as broken; only the envelope's invalid list says why.
func TestBrokenDefinitionKeepsComponent(t *testing.T) {
	cfg := config(t)
	path := filepath.Join(cfg.Definitions, "backup.json")
	os.WriteFile(path, []byte(`{"id":"backup","title":"Backup","expect_every":"26h"}`), 0o644)
	Run(context.Background(), cfg)
	if _, ok, _ := spec.LoadComponent(cfg.Components, "backup"); !ok {
		t.Fatal("no component after the first collect")
	}
	os.WriteFile(path, []byte(`{"id":"backup","title":"Backup","expect_evry":"26h"}`), 0o644) // typo
	res, _ := Run(context.Background(), cfg)
	c, ok, _ := spec.LoadComponent(cfg.Components, "backup")
	if !ok {
		t.Fatalf("a typo in the definition deleted the component: %v", res.Lines)
	}
	// It reads as its reporting broken, with why, and keeps what the definition said of it.
	if c.Status != spec.Unknown || c.Title != "Backup" || c.ExpectEvery != "26h" || c.Reporting == nil ||
		!strings.Contains(c.Reporting.Error, "expect_evry") || c.Reporting.LastGoodAt == nil {
		t.Fatalf("broken definition's component: %s", MarshalIndent(c))
	}
	since := c.Reporting.Since
	cfg.Now = func() time.Time { return time.Now().Add(time.Hour) }
	Run(context.Background(), cfg)
	if c, _, _ := spec.LoadComponent(cfg.Components, "backup"); c.Reporting == nil || !c.Reporting.Since.Equal(since) {
		t.Fatalf("still broken an hour later: reporting %+v, want since %s", c.Reporting, since)
	}
	// Fixed: back to normal. Deleted: gone.
	os.WriteFile(path, []byte(`{"id":"backup","title":"Backup","expect_every":"26h"}`), 0o644)
	Run(context.Background(), cfg)
	if c, _, _ := spec.LoadComponent(cfg.Components, "backup"); c.Reporting != nil || c.Status == spec.Unknown {
		t.Fatalf("fixed definition: %s", MarshalIndent(c))
	}
	os.Remove(path)
	Run(context.Background(), cfg)
	if _, ok, _ := spec.LoadComponent(cfg.Components, "backup"); ok {
		t.Fatal("a deleted definition left its component")
	}
}
