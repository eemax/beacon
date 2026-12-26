package spec

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDeskSnapshotBounds(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, deskSnapshot)
	limit := "{}" + strings.Repeat(" ", (1<<20)-2)
	for _, doc := range []string{"null", "[]", "{}", "{}{}", "{\"k\":\"\xff\"}", limit, limit + " "} {
		if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		want := doc == limit || doc == "{}"
		if got := LoadDesk(dir) != nil; got != want {
			t.Errorf("snapshot (%d bytes): accepted=%v, want %v", len(doc), got, want)
		}
	}
}

func TestDeskRegularFilesOnly(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte(`{"ticks":[120],"next":180}`), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, deskSnapshot)
	if err := os.Symlink(target, file); err != nil {
		t.Fatal(err)
	}
	if LoadDesk(dir) != nil {
		t.Fatal("followed snapshot symlink")
	}
	if err := WriteFileAtomic(file, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, deskHistory)); err != nil {
		t.Fatal(err)
	}
	if desk := LoadDesk(dir); string(desk["ticks"]) != "[]" || string(desk["next"]) != "0" {
		t.Fatal("followed history symlink")
	}
	link := filepath.Join(t.TempDir(), "components")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if LoadDesk(link) != nil {
		t.Fatal("followed components symlink")
	}
	fifoDir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(fifoDir, deskSnapshot), 0o600); err != nil {
		t.Fatal(err)
	}
	if LoadDesk(fifoDir) != nil {
		t.Fatal("accepted FIFO")
	}
}

func TestDeskTickLimit(t *testing.T) {
	dir := t.TempDir()
	for i := int64(1); i <= 93; i++ {
		if err := RecordDeskTick(dir, i*60, 0); err != nil {
			t.Fatal(err)
		}
	}
	// A slow collect finishing late must not rewind a newer observation.
	if err := RecordDeskTick(dir, 91*60+1, 0); err != nil {
		t.Fatal(err)
	}
	clock := readDeskClock(dir)
	if len(clock.Ticks) != 90 || clock.Ticks[0] != 4*60 || clock.Ticks[89] != 93*60 || clock.Next != 94*60 {
		t.Fatalf("unexpected history: %+v", clock)
	}
}
