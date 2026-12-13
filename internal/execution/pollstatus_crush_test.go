package execution

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestCrushInterruptReturnsIdle(t *testing.T) {
	for _, tc := range []struct {
		name, frame string
		launchedAt  time.Time
	}{
		{"initial", "startup", time.Time{}},
		{"revived", "finished", time.Now()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := buildModel(t)
			defaultEngine(t, m)
			data, err := os.ReadFile("../status/testdata/crush/1.0.0/" + tc.frame + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			sess := store.Session{ID: "crush-interrupt", Tool: "crush", Status: status.Starting, AgentLaunchedAt: tc.launchedAt}
			m.poller.statusSources["crush"] = "claude-hooks"
			writeHookStatus(t, m, sess.ID, status.Working)
			if got := deriveStatus(t, m, sess, string(data), true); got != status.Working {
				t.Fatalf("before interrupt = %q want working", got)
			}
			writeHookStatus(t, m, sess.ID, status.Idle)
			if got := deriveStatus(t, m, sess, string(data), true); got != status.Idle {
				t.Fatalf("after interrupt = %q want idle", got)
			}
		})
	}
}

func TestCrushStaleStatusIsIgnored(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.0.0/idle.txt")
	if err != nil {
		t.Fatal(err)
	}
	sess := store.Session{ID: "crush-stale", Name: "crush-stale", Tool: "crush", Cwd: t.TempDir(), Status: status.Starting, AgentSessionID: "conv-b"}
	testenv.Must(t, m.store.CreateSession(sess))
	m.poller.statusSources["crush"] = "claude-hooks"
	if err := os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(sess.ID)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.poller.hooks.StatusFile(sess.ID), []byte("finished conv-a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := deriveStatus(t, m, sess, string(data), true); got != status.Idle {
		t.Fatalf("stale completion = %q want idle", got)
	}
	finished, err := os.ReadFile("../status/testdata/crush/1.0.0/finished.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.poller.hooks.StatusFile(sess.ID), []byte("finished conv-b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := deriveStatus(t, m, sess, string(finished), true); got != status.Finished {
		t.Fatalf("current completion = %q want finished", got)
	}
}

func TestCrushHookReportForADeletedRowFallsBackToThePane(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.0.0/idle.txt")
	if err != nil {
		t.Fatal(err)
	}
	sess := store.Session{ID: "crush-deleted", Tool: "crush", Status: status.Starting, AgentSessionID: "conv-b"}
	m.poller.statusSources["crush"] = "claude-hooks"
	testenv.Must(t, os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(sess.ID)), 0o755))
	testenv.Must(t, os.WriteFile(m.poller.hooks.StatusFile(sess.ID), []byte("finished conv-a"), 0o644))
	if got, err := m.poller.paneVerdict(sess, string(data), true, map[string]uint64{}); err != nil || got != status.Idle {
		t.Fatalf("deleted row verdict = %q, %v; want idle", got, err)
	}
}

func TestCrushHookConversationLookupFailureIsReturned(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	stored := store.Session{ID: "crush-lookup-error", Name: "crush-lookup-error", Tool: "crush", Cwd: t.TempDir(), Status: status.Starting, AgentSessionID: "conv-b"}
	testenv.Must(t, m.store.CreateSession(stored))
	m.poller.statusSources["crush"] = "claude-hooks"
	testenv.Must(t, os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(stored.ID)), 0o755))
	testenv.Must(t, os.WriteFile(m.poller.hooks.StatusFile(stored.ID), []byte("working conv-a"), 0o644))
	testenv.Must(t, m.store.Close())
	if _, err := m.poller.paneVerdict(stored, "", true, map[string]uint64{}); err == nil {
		t.Fatal("conversation lookup returned no error after the store failed")
	}
}

func TestCrushWorkingReportUsesTheCurrentConversation(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.0.0/finished.txt")
	if err != nil {
		t.Fatal(err)
	}
	stored := store.Session{ID: "crush-current", Name: "crush-current", Tool: "crush", Cwd: t.TempDir(), Status: status.Starting, AgentSessionID: "conv-b", AgentLaunchedAt: time.Now()}
	testenv.Must(t, m.store.CreateSession(stored))
	snapshot := stored
	snapshot.AgentSessionID = "conv-a"
	m.poller.statusSources["crush"] = "claude-hooks"
	testenv.Must(t, os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(stored.ID)), 0o755))
	testenv.Must(t, os.WriteFile(m.poller.hooks.StatusFile(stored.ID), []byte("working conv-b"), 0o644))
	if got := deriveStatus(t, m, snapshot, string(data), true); got != status.Working {
		t.Fatalf("current conversation's working report = %q want working", got)
	}
}

func TestCrushIdleReportYieldsToAnOpenDialog(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.0.0/model-picker.txt")
	if err != nil {
		t.Fatal(err)
	}
	sess := store.Session{ID: "crush-dialog", Tool: "crush", Status: status.Idle, AgentLaunchedAt: time.Now()}
	m.poller.statusSources["crush"] = "claude-hooks"
	writeHookStatus(t, m, sess.ID, status.Idle)
	if got := deriveStatus(t, m, sess, string(data), true); got != status.Waiting {
		t.Fatalf("open model picker = %q want waiting", got)
	}
}

func TestCrushStatusHooksDistinguishRevivedHistoryFromNewTurn(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.0.0/finished.txt")
	if err != nil {
		t.Fatal(err)
	}
	pane := string(data)
	sess := store.Session{ID: "crush-revived", Tool: "crush", Status: status.Starting, AgentLaunchedAt: time.Now()}
	m.poller.statusSources["crush"] = "claude-hooks"

	writeHookStatus(t, m, sess.ID, status.Idle)
	if got := deriveStatus(t, m, sess, pane, true); got != status.Idle {
		t.Fatalf("unchanged revived history = %q want idle", got)
	}
	writeHookStatus(t, m, sess.ID, status.Working)
	if got := deriveStatus(t, m, sess, pane, true); got != status.Working {
		t.Fatalf("new turn = %q want working", got)
	}
	writeHookStatus(t, m, sess.ID, status.Finished)
	if got := deriveStatus(t, m, sess, pane, true); got != status.Finished {
		t.Fatalf("completed turn = %q want finished", got)
	}
}
