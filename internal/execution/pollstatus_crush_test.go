package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/lifecyclehook"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/testfixture"
)

// hookLine is the status line a launch's hooks write: the state, the
// conversation it speaks for, and the launch.
func hookLine(state, conversation string, launchedAt time.Time) string {
	return fmt.Sprintf("%s %s %d", state, conversation, store.LaunchStamp(launchedAt))
}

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
			data, err := os.ReadFile("../status/testdata/crush/1.1.0/" + tc.frame + ".txt")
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
	data, err := os.ReadFile("../status/testdata/crush/1.1.0/idle.txt")
	if err != nil {
		t.Fatal(err)
	}
	sess := store.Session{ID: "crush-stale", Name: "crush-stale", Tool: "crush", Cwd: t.TempDir(), Status: status.Starting, AgentSessionID: "conv-b"}
	testenv.Must(t, m.store.CreateSession(sess))
	m.poller.statusSources["crush"] = "claude-hooks"
	if err := os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(sess.ID)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.poller.hooks.StatusFile(sess.ID), []byte(hookLine("finished", "conv-a", sess.AgentLaunchedAt)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := deriveStatus(t, m, sess, string(data), true); got != status.Idle {
		t.Fatalf("stale completion = %q want idle", got)
	}
	finished, err := os.ReadFile("../status/testdata/crush/1.1.0/finished.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.poller.hooks.StatusFile(sess.ID), []byte(hookLine("finished", "conv-b", sess.AgentLaunchedAt)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := deriveStatus(t, m, sess, string(finished), true); got != status.Finished {
		t.Fatalf("current completion = %q want finished", got)
	}
}

func TestCrushDeathObservationClearsAnEarlierConversationGuard(t *testing.T) {
	m := buildModel(t)
	createSession(t, m, "crush-dead-guard", t.TempDir(), "")
	sess := m.sessionRows()[0]
	testPollMessage(m.poller.Step())
	testenv.Must(t, m.store.SetAgentSessionID(sess.ID, "conv-c"))
	m.poller.statusReports[sess.ID] = reportOrigin{conversation: "conv-b"}
	testenv.Must(t, m.tmux.Kill(sess.ID))
	testPollMessage(m.poller.Step())
	got, err := m.store.Get(sess.ID)
	testenv.Must(t, err)
	if got.Status != status.Dead {
		t.Fatalf("status = %q, want dead after the earlier conversation guard expires", got.Status)
	}
	if guard := m.poller.statusReports[sess.ID]; guard != (reportOrigin{}) {
		t.Fatalf("guard = %+v, want it cleared", guard)
	}
}

func TestCrushHookReportForADeletedRowFallsBackToThePane(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.1.0/idle.txt")
	if err != nil {
		t.Fatal(err)
	}
	sess := store.Session{ID: "crush-deleted", Tool: "crush", Status: status.Starting, AgentSessionID: "conv-b"}
	m.poller.statusSources["crush"] = "claude-hooks"
	testenv.Must(t, os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(sess.ID)), 0o755))
	testenv.Must(t, os.WriteFile(m.poller.hooks.StatusFile(sess.ID), []byte(hookLine("finished", "conv-a", sess.AgentLaunchedAt)), 0o644))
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
	testenv.Must(t, os.WriteFile(m.poller.hooks.StatusFile(stored.ID), []byte(hookLine("working", "conv-a", stored.AgentLaunchedAt)), 0o644))
	testenv.Must(t, m.store.Close())
	if _, err := m.poller.paneVerdict(stored, "", true, map[string]uint64{}); err == nil {
		t.Fatal("conversation lookup returned no error after the store failed")
	}
}

func TestCrushWorkingReportUsesTheCurrentConversation(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.1.0/finished.txt")
	if err != nil {
		t.Fatal(err)
	}
	stored := store.Session{ID: "crush-current", Name: "crush-current", Tool: "crush", Cwd: t.TempDir(), Status: status.Starting, AgentSessionID: "conv-b", AgentLaunchedAt: time.Now()}
	testenv.Must(t, m.store.CreateSession(stored))
	snapshot := stored
	snapshot.AgentSessionID = "conv-a"
	m.poller.statusSources["crush"] = "claude-hooks"
	testenv.Must(t, os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(stored.ID)), 0o755))
	row, err := m.store.Get(stored.ID)
	testenv.Must(t, err)
	testenv.Must(t, os.WriteFile(m.poller.hooks.StatusFile(stored.ID), []byte(hookLine("working", "conv-b", row.AgentLaunchedAt)), 0o644))
	if got := deriveStatus(t, m, snapshot, string(data), true); got != status.Working {
		t.Fatalf("current conversation's working report = %q want working", got)
	}
	if accepted := m.poller.statusReports[snapshot.ID]; accepted.conversation != "conv-b" {
		t.Fatalf("accepted conversation = %q, want conv-b", accepted.conversation)
	}
}

// A revived launch resumes the same conversation, so the conversation alone
// cannot tell the row's reports from the outgoing launch's. A line names
// its launch, and only the row's own is read.
func TestCrushReportFromAReplacedLaunchLeavesTheStatusToThePane(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	working, err := os.ReadFile("../status/testdata/crush/1.1.0/working.txt")
	if err != nil {
		t.Fatal(err)
	}
	finished, err := os.ReadFile("../status/testdata/crush/1.1.0/finished.txt")
	if err != nil {
		t.Fatal(err)
	}
	launchedAt := time.Now()
	replaced, current := store.LaunchStamp(launchedAt.Add(-time.Minute)), store.LaunchStamp(launchedAt)
	sess := store.Session{ID: "crush-replaced", Tool: "crush", Status: status.Working, AgentSessionID: "conv-a", AgentLaunchedAt: launchedAt}
	m.poller.statusSources["crush"] = "claude-hooks"

	writeHookStatus(t, m, sess.ID, fmt.Sprintf("idle conv-a %d", replaced))
	if got := deriveStatus(t, m, sess, string(working), true); got != status.Working {
		t.Fatalf("a replaced launch's idle = %q want working", got)
	}
	if accepted, ok := m.poller.statusReports[sess.ID]; ok {
		t.Fatalf("a replaced launch's report was accepted as %+v", accepted)
	}
	writeHookStatus(t, m, sess.ID, fmt.Sprintf("finished conv-a %d", current))
	if got := deriveStatus(t, m, sess, string(finished), true); got != status.Finished {
		t.Fatalf("the row's own completion = %q want finished", got)
	}
	if accepted := m.poller.statusReports[sess.ID]; accepted.conversation != "conv-a" || accepted.launch == nil || *accepted.launch != current {
		t.Fatalf("accepted report = %+v, want conv-a from launch %d", accepted, current)
	}
}

func TestCrushStatusTransitionEmitsTheAcceptedConversation(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	tool := m.cfg.Tools["crush"]
	tool.Command = testfixture.Cat()
	m.cfg.Tools["crush"] = tool
	m.poller.statusSources["crush"] = "claude-hooks"
	createSessionOn(t, m, "crush-event", "crush", t.TempDir())
	snapshot := m.sessionRows()[0]
	snapshot.Status = status.Idle
	snapshot.AgentLaunchedAt = time.Now()
	testenv.Must(t, m.store.UpdateStatus(snapshot.ID, status.Idle))
	testenv.Must(t, m.store.SetAgentSessionID(snapshot.ID, "conv-a"))
	snapshot.AgentSessionID = "conv-a"
	previousFollow := followDuringPoll
	t.Cleanup(func() { followDuringPoll = previousFollow })
	followDuringPoll = func(p *Runner, row *store.Session, agentAlive, paneGone bool) error {
		if row.ID == snapshot.ID {
			if err := p.store.SetAgentSessionID(row.ID, "conv-b"); err != nil {
				return err
			}
		}
		return nil
	}
	testenv.Must(t, os.MkdirAll(filepath.Dir(m.poller.hooks.StatusFile(snapshot.ID)), 0o755))
	row, err := m.store.Get(snapshot.ID)
	testenv.Must(t, err)
	testenv.Must(t, os.WriteFile(m.poller.hooks.StatusFile(snapshot.ID), []byte(hookLine("working", "conv-b", row.AgentLaunchedAt)), 0o644))
	rec := &lifecyclehook.Recorder{}
	m.poller.events = rec
	testPollMessage(m.poller.Step())
	for _, event := range rec.Events() {
		if event.Name == lifecyclehook.EventSessionState {
			if event.Session.AgentSessionID != "conv-b" {
				t.Fatalf("emitted conversation = %q, want conv-b", event.Session.AgentSessionID)
			}
			return
		}
	}
	t.Fatalf("no session_state event emitted: %+v", rec.Events())
}

func TestCrushIdleReportYieldsToAnOpenDialog(t *testing.T) {
	m := buildModel(t)
	defaultEngine(t, m)
	data, err := os.ReadFile("../status/testdata/crush/1.1.0/model-picker.txt")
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
	data, err := os.ReadFile("../status/testdata/crush/1.1.0/finished.txt")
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
