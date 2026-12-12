package agentsession

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const crushListAfterFirstTurn = `[
  {
    "id": "e14bb1a9ae08ef12",
    "uuid": "49b59614-8228-4eeb-a62c-ea3a752ef61f",
    "title": "Reply exactly CRUSH_FIXTURE_OK",
    "created": "2026-12-12T15:30:54+01:00",
    "modified": "2026-12-12T15:31:31+01:00"
  }
]
`

const crushCapturedID = "49b59614-8228-4eeb-a62c-ea3a752ef61f"

func stubCrushList(t *testing.T, list func(cwd string) (string, error)) {
	t.Helper()
	saved := crushSessionList
	crushSessionList = func(cwd string, _ Env) ([]crushSession, error) {
		out, err := list(cwd)
		if err != nil {
			return nil, err
		}
		return parseCrushSessions([]byte(out))
	}
	t.Cleanup(func() { crushSessionList = saved })
}

func TestParseCrushSessionsReadsTheRealList(t *testing.T) {
	sessions, err := parseCrushSessions([]byte(crushListAfterFirstTurn))
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	session := sessions[0]
	if session.UUID != crushCapturedID || session.Created.IsZero() || session.Modified.IsZero() {
		t.Fatalf("session = %+v", session)
	}
	if session.ID != "e14bb1a9ae08ef12" {
		t.Fatalf("display id = %q", session.ID)
	}
	if _, err := parseCrushSessions([]byte("[]")); err != nil {
		t.Fatalf("empty list: %v", err)
	}
}

func TestParseCrushSessionsRefusesMalformedOutput(t *testing.T) {
	for _, out := range []string{"", "Not logged in", `{"uuid":"49b59614-8228-4eeb-a62c-ea3a752ef61f"}`, `[{"uuid":"x","created":"yesterday","modified":"2026-12-12T15:31:31+01:00"}]`, `[{"uuid":"x","created":"2026-12-12T15:30:54+01:00","modified":"yesterday"}]`} {
		if _, err := parseCrushSessions([]byte(out)); err == nil {
			t.Fatalf("parseCrushSessions(%q) accepted it", out)
		}
	}
}

func TestCaptureCrushTakesTheUUIDCreatedAfterLaunch(t *testing.T) {
	cwd := t.TempDir()
	stubCrushList(t, func(string) (string, error) { return crushListAfterFirstTurn, nil })
	launched := time.Date(2026, 12, 12, 14, 30, 50, 0, time.UTC)
	if id, ok := Capture("crush", cwd, launched, nil, ""); !ok || id != crushCapturedID {
		t.Fatalf("Capture = %q %v, want %s", id, ok, crushCapturedID)
	}
	if id, ok := Capture("crush", cwd, launched, map[string]bool{crushCapturedID: true}, ""); ok {
		t.Fatalf("Capture took a claimed session %q", id)
	}
	if id, ok := Capture("crush", cwd, launched.Add(time.Hour), nil, ""); ok {
		t.Fatalf("Capture took a session older than the launch: %q", id)
	}
}

func TestCaptureCrushPicksTheEarliestUnclaimedCreation(t *testing.T) {
	cwd := t.TempDir()
	first, second := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	list := `[` +
		`{"uuid":"` + second + `","created":"2026-12-12T14:32:30Z","modified":"2026-12-12T14:32:10Z"},` +
		`{"uuid":"` + first + `","created":"2026-12-12T14:32:10Z","modified":"2026-12-12T14:32:40Z"},` +
		`{"uuid":"bad id; rm","created":"2026-12-12T14:32:00Z","modified":"2026-12-12T14:32:00Z"}]`
	stubCrushList(t, func(string) (string, error) { return list, nil })
	launched := time.Date(2026, 12, 12, 14, 32, 5, 0, time.UTC)
	if id, ok := Capture("crush", cwd, launched, nil, ""); !ok || id != first {
		t.Fatalf("Capture = %q %v, want %s", id, ok, first)
	}
	if id, ok := Capture("crush", cwd, launched, map[string]bool{first: true}, ""); !ok || id != second {
		t.Fatalf("Capture with the first claimed = %q %v, want %s", id, ok, second)
	}
}

func TestCrushListFailureCapturesNothing(t *testing.T) {
	cwd := t.TempDir()
	stubCrushList(t, func(string) (string, error) { return "", errors.New("crush: not logged in") })
	if id, ok := Capture("crush", cwd, time.Time{}, nil, ""); ok {
		t.Fatalf("Capture = %q on a failed list", id)
	}
	if _, ok := Snapshot("crush", cwd); ok {
		t.Fatal("Snapshot succeeded on a failed list")
	}
	if _, err := Saved("crush", "none", crushCapturedID, Launch{Cwd: cwd}); err == nil {
		t.Fatal("Saved reported no error on a failed list")
	}
}

func TestRecaptureCrushBindsTheSessionThatMoved(t *testing.T) {
	cwd := t.TempDir()
	document := crushListAfterFirstTurn
	stubCrushList(t, func(string) (string, error) { return document, nil })
	snapshot, ok := Snapshot("crush", cwd)
	if !ok || len(snapshot) != 1 {
		t.Fatalf("Snapshot = %v %v", snapshot, ok)
	}
	if id, ok := Recapture("crush", cwd, snapshot, nil); ok {
		t.Fatalf("Recapture bound %q before it moved", id)
	}
	document = `[{"uuid":"` + crushCapturedID + `","created":"2026-12-12T14:30:54Z","modified":"2026-12-12T14:32:31Z"}]`
	if id, ok := Recapture("crush", cwd, snapshot, nil); !ok || id != crushCapturedID {
		t.Fatalf("Recapture = %q %v, want %s", id, ok, crushCapturedID)
	}
	if saved, err := Saved("crush", "none", crushCapturedID, Launch{Cwd: cwd}); err != nil || !saved {
		t.Fatalf("Saved = %v %v", saved, err)
	}
}

func TestCrushSessionListRunsInTheSessionDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake crush is a shell script")
	}
	bin := t.TempDir()
	script := `#!/bin/sh
[ "$*" = "session list --json" ] || exit 2
printf '[{"uuid":"49b59614-8228-4eeb-a62c-ea3a752ef61f","created":"2026-12-12T14:30:54Z","modified":"2026-12-12T14:31:31Z"}]\n'
printf '%s\n' "$(pwd -P)" > "$CRUSH_TEST_CWD"
`
	if err := os.WriteFile(filepath.Join(bin, "crush"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	cwdFile := filepath.Join(t.TempDir(), "cwd")
	t.Setenv("CRUSH_TEST_CWD", cwdFile)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	launched := time.Date(2026, 12, 12, 14, 30, 50, 0, time.UTC)
	if id, ok := Capture("crush", cwd, launched, nil, ""); !ok || id != crushCapturedID {
		t.Fatalf("Capture = %q %v, want %s", id, ok, crushCapturedID)
	}
	got, err := os.ReadFile(cwdFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != resolvePath(cwd)+"\n" {
		t.Fatalf("crush ran in %q, want %q", got, resolvePath(cwd))
	}
}
