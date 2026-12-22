package execution

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/sessioncmd"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/google/uuid"
)

// A UserPromptSubmit hook that takes longer than the submit check leaves the
// composer empty while it runs, so the check sees the paste leave. Claude
// Code puts a prompt the hook blocks back into the composer and fires no
// hook event after it. The message must never read delivered, and the
// session must come back to rest instead of reading working for good.
func TestInboxRecordsAMessageASlowSubmitHookBlocksAsUnsubmitted(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	sess := restingHookedSession(t, m, "claude-slow-hook")
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, sess.ID, "BLOCKME rebase on main\nthen run the suite")

	seen := pollMessage(t, m, sess.ID, sender, id, "unsubmitted")
	if !slices.Contains(seen, "submitted") {
		t.Fatalf("fixture no longer reproduces the hazard: the check must outlast the submit check, states seen %v", seen)
	}
	if slices.Contains(seen, "delivered") {
		t.Fatalf("a message a hook blocked read delivered on the way, states seen %v", seen)
	}
	state := messageStatus(t, m, sender, id)
	if state.DeliveredAt != "" || !strings.Contains(state.Reason, "without reporting a turn") {
		t.Fatalf("a message a hook blocked reads %q", sessioncmd.FormatMessageState(state))
	}
	if composerHoldsPaste(t, m, sess.ID) == "" {
		t.Fatal("fixture no longer reproduces the hazard: the blocked paste must be back in the composer")
	}
	assertSessionAtRest(t, m, sess.ID)
}

// The same block, reported by a manager started while the message waited on
// its turn, as after a restart: the wait lives in the store, not in the
// manager that typed the message in.
func TestInboxSettlesABlockedMessageAcrossAManagerRestart(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	sess := restingHookedSession(t, m, "claude-slow-hook")
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, sess.ID, "BLOCKME rebase on main\nthen run the suite")

	pollMessage(t, m, sess.ID, sender, id, "submitted")
	m.poller = New(Dependencies{Store: m.store, TMux: m.tmux, Engine: m.poller.engine, Hooks: m.hooks, Git: m.gitDrv}, OptionsFromConfig(m.cfg))
	if seen := pollMessage(t, m, sess.ID, sender, id, "unsubmitted"); slices.Contains(seen, "delivered") || slices.Contains(seen, "dropped") {
		t.Fatalf("the restarted manager settled a blocked message through %v", seen)
	}
	assertSessionAtRest(t, m, sess.ID)
}

// A fast hook puts the paste back before the submit check sees it leave. The
// paste is retried, refused each time, and recorded unsubmitted.
func TestInboxRecordsAMessageAFastSubmitHookBlocksAsUnsubmitted(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	sess := restingHookedSession(t, m, "claude-fast-hook")
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, sess.ID, "BLOCKME rebase on main\nthen run the suite")

	if seen := pollMessage(t, m, sess.ID, sender, id, "unsubmitted"); slices.Contains(seen, "delivered") {
		t.Fatalf("a message a hook blocked read delivered on the way, states seen %v", seen)
	}
	if composerHoldsPaste(t, m, sess.ID) == "" {
		t.Fatal("fixture no longer reproduces the hazard: the blocked paste must be back in the composer")
	}
	assertSessionAtRest(t, m, sess.ID)
}

// A slow hook that lets the prompt through reads submitted while it checks
// and delivered once the turn reports, stamped with the time it was sent.
func TestInboxDeliversAMessageASlowSubmitHookPasses(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	sess := restingHookedSession(t, m, "claude-slow-hook")
	sender := senderSession(t, m)
	before := time.Now()
	id := sendFrom(t, m, sender, sess.ID, "rebase on main\nthen run the suite")

	pollMessage(t, m, sess.ID, sender, id, "submitted")
	checking := time.Now()
	if state := messageStatus(t, m, sender, id); state.DeliveredAt != "" {
		t.Fatalf("a message still waiting on its turn reads %q", sessioncmd.FormatMessageState(state))
	}
	if seen := pollMessage(t, m, sess.ID, sender, id, "delivered"); slices.Contains(seen, "unsubmitted") {
		t.Fatalf("a message the hook let through settled through %v", seen)
	}
	msg, err := m.store.Message(id, sender)
	testenv.Must(t, err)
	if msg.DeliveredAt.Before(before) || msg.DeliveredAt.After(checking) {
		t.Fatalf("delivered at %s, sent between %s and %s", msg.DeliveredAt, before, checking)
	}
	settledPane(t, m, sess.ID, "Reply from stand-in.")
	pollSession(t, m, sess.ID, status.Finished)
}

// With no hook of the user's in the way the turn reports at once, and the
// message is delivered without ever reading unsubmitted.
func TestInboxDeliversAMessageAFastSubmitHookPasses(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	sess := restingHookedSession(t, m, "claude-fast-hook")
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, sess.ID, "rebase on main\nthen run the suite")

	if seen := pollMessage(t, m, sess.ID, sender, id, "delivered"); slices.Contains(seen, "unsubmitted") {
		t.Fatalf("a message the session took settled through %v", seen)
	}
	settledPane(t, m, sess.ID, "Reply from stand-in.")
	pollSession(t, m, sess.ID, status.Finished)
}

// A session whose hooks wrote before but report nothing for this submit,
// as when its hooks were turned off since, is judged by its composer alone,
// the way a session without hooks is.
func TestInboxDeliversAMessageWhoseSubmitTheHooksNeverReport(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	m.poller.statusSources["claude-plain"] = hooks.StatusSourceClaude
	budget := automaticDeliveryTimeout
	automaticDeliveryTimeout = 3 * time.Second
	t.Cleanup(func() { automaticDeliveryTimeout = budget })
	sess := spawnedSession(t, m, "claude-plain")
	settledPane(t, m, sess.ID, "Try ")
	writeHookStatus(t, m, sess.ID, status.Finished)
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, sess.ID, "rebase on main\nthen run the suite")

	if seen := pollMessage(t, m, sess.ID, sender, id, "delivered"); slices.Contains(seen, "submitted") || slices.Contains(seen, "unsubmitted") {
		t.Fatalf("a message whose submit no hook reported settled through %v", seen)
	}
	if composerHoldsPaste(t, m, sess.ID) != "" {
		t.Fatal("fixture no longer submits the paste")
	}
}

// A message behind a blocked paste is held once the session comes to rest
// with that paste in its composer. Once the person clears it the composer
// is empty, and the next message goes in and is delivered.
func TestInboxDeliversTheNextMessageOnceABlockedPasteIsCleared(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	sess := restingHookedSession(t, m, "claude-slow-hook")
	sender := senderSession(t, m)
	blocked := sendFrom(t, m, sender, sess.ID, "BLOCKME rebase on main\nthen run the suite")
	pollMessage(t, m, sess.ID, sender, blocked, "unsubmitted")

	next := sendFrom(t, m, sender, sess.ID, "then open the pull request")
	pollSession(t, m, sess.ID, status.Finished)
	if state := messageStatus(t, m, sender, next); state.State != "held" || !strings.Contains(state.Reason, "has text in its prompt") {
		t.Fatalf("a message behind the blocked paste reads %q", sessioncmd.FormatMessageState(state))
	}

	testenv.Must(t, m.tmux.SendKeys(sess.ID, "C-c"))
	if seen := pollMessage(t, m, sess.ID, sender, next, "delivered"); !slices.Contains(seen, "submitted") {
		t.Fatalf("the next message settled through %v", seen)
	}
	pollSession(t, m, sess.ID, status.Finished)
}

// What settles a submitted message is the hooks' report and the session's
// rest, on every platform: a turn event delivers it, a session still busy
// leaves it waiting, and one at rest or gone with no turn reported retires
// it as unsubmitted.
func TestASubmittedMessageSettlesOnATurnEventOrARestWithoutOne(t *testing.T) {
	for _, tc := range []struct {
		name, report, derived string
		alive                 bool
		want                  string
	}{
		{"a tool call", status.Working, status.Working, true, "delivered"},
		{"a prompt for permission", status.Waiting, status.Waiting, true, "delivered"},
		{"the end of the turn", status.Finished, status.Finished, true, "delivered"},
		{"a failed request", status.Errored, status.Errored, true, "delivered"},
		{"a check still running", hooks.Submitted, status.Working, true, "submitted"},
		{"a rest with no turn", hooks.Submitted, status.Finished, true, "unsubmitted"},
		{"a session restarted", status.Idle, status.Idle, true, "unsubmitted"},
		{"an agent gone", hooks.Submitted, status.Working, false, "unsubmitted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := buildModel(t)
			m.poller.statusSources["claude"] = hooks.StatusSourceClaude
			sess := store.Session{ID: uuid.NewString()[:8], Name: "worker", Tool: "claude", Cwd: t.TempDir(), Status: status.Working, CreatedAt: time.Now()}
			testenv.Must(t, m.store.CreateSession(sess))
			sender := senderSession(t, m)
			id := sendFrom(t, m, sender, sess.ID, "rebase on main")
			sent := time.Now()
			if claimed, err := m.store.ClaimMessage(id, sent); err != nil || !claimed {
				t.Fatalf("ClaimMessage: %v, %v", claimed, err)
			}
			testenv.Must(t, m.store.MarkSubmitted(id, sent))
			next := sendFrom(t, m, sender, sess.ID, "then run the suite")
			writeHookStatus(t, m, sess.ID, tc.report)

			delivered, err := m.poller.maybeDeliverInbox(sess, "", tc.derived, tc.alive)
			if delivered || (err != nil) != (tc.want == "unsubmitted") {
				t.Fatalf("settling returned %v, %v", delivered, err)
			}
			if state := messageStatus(t, m, sender, id); state.State != tc.want {
				t.Fatalf("the message reads %q, want %s", sessioncmd.FormatMessageState(state), tc.want)
			}
			if behind, err := m.store.Message(next, sender); err != nil || !behind.ClaimedAt.IsZero() {
				t.Fatalf("the message behind it was typed in the same pass: %+v, %v", behind, err)
			}
		})
	}
}

// A filesystem that keeps file times to the second gives two reports
// written inside one second the same time. A submit after a blocked prompt
// writes the word already there, so the send is told of it by the report it
// cleared, not by the time.
func TestASubmitIsToldFromAnEarlierOneWrittenAtTheSameFileTime(t *testing.T) {
	m := buildModel(t)
	m.poller.statusSources["claude"] = hooks.StatusSourceClaude
	sess := store.Session{ID: uuid.NewString()[:8], Name: "worker", Tool: "claude"}
	tick := time.Now().Truncate(time.Second)
	report := func(state string) {
		t.Helper()
		writeHookStatus(t, m, sess.ID, state)
		testenv.Must(t, os.Chtimes(m.hooks.StatusFile(sess.ID), tick, tick))
	}
	await := func(before hooks.Report) (hooks.Report, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		report, reported, err := m.poller.awaitSubmitReport(ctx, sess, before)
		if err != nil {
			t.Fatalf("awaitSubmitReport: %v", err)
		}
		return report, reported
	}

	report(hooks.Submitted)
	before, reporting, err := m.poller.submitBaseline(sess)
	if err != nil || !reporting {
		t.Fatalf("submitBaseline = %+v, %v, %v", before, reporting, err)
	}
	report(hooks.Submitted)
	if got, reported := await(before); !reported || got.State != hooks.Submitted {
		t.Fatalf("a submit written at the file time of the one before it went unseen: %+v, %v", got, reported)
	}

	// A whole turn inside one such second ends on the word it began from.
	// That goes unseen and is left to the composer, which reads a prompt the
	// session took as delivered.
	report(status.Finished)
	before, reporting, err = m.poller.submitBaseline(sess)
	if err != nil || !reporting || before.State != status.Finished {
		t.Fatalf("submitBaseline = %+v, %v, %v", before, reporting, err)
	}
	report(status.Finished)
	if got, reported := await(before); reported {
		t.Fatalf("a report equal to the one before the send read as new: %+v", got)
	}
}

// restingHookedSession starts a hooked Claude Code stand-in and polls until
// the manager reads it at rest with its first frame drawn.
func restingHookedSession(t *testing.T, m *harness, tool string) store.Session {
	t.Helper()
	sess := spawnedSession(t, m, tool)
	settledPane(t, m, sess.ID, "Claude Code v2.1.335")
	pollSession(t, m, sess.ID, status.Idle)
	return sess
}

// pollMessage drives the poll loop until a message reads want, and returns
// every state its sender could have read on the way. A pass that leaves a
// message unsent ends on the notice the status bar shows, and any other
// failure fails the test.
func pollMessage(t *testing.T, m *harness, sessionID, senderID string, id int64, want string) []string {
	t.Helper()
	var seen []string
	if !testenv.WaitFor(60*time.Second, func() bool {
		state := messageStatus(t, m, senderID, id).State
		if len(seen) == 0 || seen[len(seen)-1] != state {
			seen = append(seen, state)
		}
		if state == want {
			return true
		}
		m.poller.SetInput(false, "")
		if err := m.poller.Step().Err; err != nil && !strings.Contains(err.Error(), "without reporting a turn") && !strings.Contains(err.Error(), "unsent in its prompt") {
			t.Fatalf("poll: %v", err)
		}
		return false
	}) {
		t.Fatalf("message %d never read %s, states seen %v\n%s", id, want, seen, inboxStall(t, m, sessionID))
	}
	return seen
}

// pollSession drives the poll loop until the stored status, the one the
// list shows, reads want.
func pollSession(t *testing.T, m *harness, id, want string) {
	t.Helper()
	var got store.Session
	if !testenv.WaitFor(30*time.Second, func() bool {
		m.applyCmd(t, m.refreshCmd())
		var err error
		got, err = m.store.Get(id)
		testenv.Must(t, err)
		return got.Status == want
	}) {
		t.Fatalf("session reads %s, want %s", got.Status, want)
	}
}

// assertSessionAtRest polls until the stored status is one a message may
// land on.
func assertSessionAtRest(t *testing.T, m *harness, id string) {
	t.Helper()
	var got store.Session
	if !testenv.WaitFor(30*time.Second, func() bool {
		m.applyCmd(t, m.refreshCmd())
		var err error
		got, err = m.store.Get(id)
		testenv.Must(t, err)
		return inboxDeliverable(got.Status)
	}) {
		t.Fatalf("session stayed %s after a blocked prompt", got.Status)
	}
}

// A revive resumes the same conversation under a new launch, and the
// outgoing launch's reporter can still write after it. The inbox takes a
// change on the session's hooks as its send's answer, and a report stamped
// for another launch or another conversation is not one: the send waits
// for the row's own.
func TestASubmitIsToldOnlyByTheRowsOwnReport(t *testing.T) {
	m := buildModel(t)
	m.poller.statusSources["claude"] = hooks.StatusSourceClaude
	sess := store.Session{ID: uuid.NewString()[:8], Name: "worker", Tool: "claude", AgentSessionID: "conv-b", AgentLaunchedAt: time.Now()}
	testenv.Must(t, m.store.CreateSession(sess))
	// A launch binds the row to the time its hooks stamp their reports with.
	testenv.Must(t, m.store.SetAgentLaunchedAt(sess.ID, sess.AgentLaunchedAt))
	current := strconv.FormatInt(store.LaunchStamp(sess.AgentLaunchedAt), 10)
	await := func() (hooks.Report, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		report, reported, err := m.poller.awaitSubmitReport(ctx, sess, hooks.Report{})
		if err != nil {
			t.Fatalf("awaitSubmitReport: %v", err)
		}
		return report, reported
	}
	for _, stale := range []struct{ name, line string }{
		{"the launch the row replaced", "working conv-b " + strconv.FormatInt(store.LaunchStamp(sess.AgentLaunchedAt)-1, 10)},
		{"another conversation", "finished conv-a " + current},
	} {
		writeHookStatus(t, m, sess.ID, stale.line)
		if got, reported := await(); reported {
			t.Errorf("a report from %s answered the send: %+v", stale.name, got)
		}
	}
	writeHookStatus(t, m, sess.ID, "working conv-b "+current)
	if got, reported := await(); !reported || got.State != status.Working {
		t.Errorf("the row's own report did not answer the send: %+v, %v", got, reported)
	}
}

// A submitted message waits for a turn the hooks report. A report stamped
// for another launch or another conversation reports none of it, so a
// session that comes to rest retires the message as unsubmitted, and the
// row's own turn delivers it.
func TestASubmittedMessageSettlesOnlyOnTheRowsOwnReport(t *testing.T) {
	launchedAt := time.Now()
	current := strconv.FormatInt(store.LaunchStamp(launchedAt), 10)
	replaced := strconv.FormatInt(store.LaunchStamp(launchedAt)-1, 10)
	for _, tc := range []struct{ name, report, want string }{
		{"the launch the row replaced", "working conv-b " + replaced, "unsubmitted"},
		{"another conversation", "finished conv-a " + current, "unsubmitted"},
		{"the row's own turn", "working conv-b " + current, "delivered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := buildModel(t)
			m.poller.statusSources["claude"] = hooks.StatusSourceClaude
			sess := store.Session{ID: uuid.NewString()[:8], Name: "worker", Tool: "claude", Cwd: t.TempDir(), AgentSessionID: "conv-b", AgentLaunchedAt: launchedAt}
			testenv.Must(t, m.store.CreateSession(sess))
			testenv.Must(t, m.store.SetAgentLaunchedAt(sess.ID, launchedAt))
			sender := senderSession(t, m)
			id := sendFrom(t, m, sender, sess.ID, "rebase on main")
			if claimed, err := m.store.ClaimMessage(id, time.Now()); err != nil || !claimed {
				t.Fatalf("ClaimMessage: %v, %v", claimed, err)
			}
			testenv.Must(t, m.store.MarkSubmitted(id, time.Now()))
			writeHookStatus(t, m, sess.ID, tc.report)

			delivered, err := m.poller.maybeDeliverInbox(sess, "", status.Idle, true)
			if delivered || (err != nil) != (tc.want == "unsubmitted") {
				t.Fatalf("settling returned %v, %v", delivered, err)
			}
			if state := messageStatus(t, m, sender, id); state.State != tc.want {
				t.Fatalf("the message reads %q, want %s", sessioncmd.FormatMessageState(state), tc.want)
			}
		})
	}
}

// A submitted message is settled by a report the row can be read to vouch
// for. While the row cannot be read the message stays submitted for a later
// pass: it is neither confirmed nor retired.
func TestASubmittedMessageWaitsWhileItsRowCannotBeRead(t *testing.T) {
	m := buildModel(t)
	m.poller.statusSources["claude"] = hooks.StatusSourceClaude
	launchedAt := time.Now()
	stored := store.Session{ID: uuid.NewString()[:8], Name: "worker", Tool: "claude", Cwd: t.TempDir(), AgentSessionID: "conv-a", AgentLaunchedAt: launchedAt}
	testenv.Must(t, m.store.CreateSession(stored))
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, stored.ID, "rebase on main")
	if claimed, err := m.store.ClaimMessage(id, time.Now()); err != nil || !claimed {
		t.Fatalf("ClaimMessage: %v, %v", claimed, err)
	}
	testenv.Must(t, m.store.MarkSubmitted(id, time.Now()))
	msg, err := m.store.Message(id, sender)
	testenv.Must(t, err)
	// The row cannot be read while the inbox's own table still takes writes.
	rowGoesUnreadable(t, m, stored.ID)
	writeHookStatus(t, m, stored.ID, "working conv-a "+strconv.FormatInt(store.LaunchStamp(launchedAt), 10))

	if err := m.poller.settleSubmit(stored, msg, status.Finished, true); err == nil || !strings.Contains(err.Error(), "could not read worker's row") {
		t.Fatalf("settling a submitted message over a row that cannot be read returned %v", err)
	}
	if msg := messageReadDirectly(t, m, sender, id); msg.SubmittedAt.IsZero() || !msg.UnsubmittedAt.IsZero() || !msg.DroppedAt.IsZero() {
		t.Fatalf("the message reads %+v while its row cannot be read", msg)
	}
}

// The wait after a send ends at once when the row cannot be read to place
// the hooks' answer. The send is recorded as submitted for a later pass,
// instead of running out its budget as an unreported send.
func TestASendIsHandedBackWhenItsRowCannotBeRead(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	m.poller.statusSources["claude-plain"] = hooks.StatusSourceClaude
	sess := spawnedSession(t, m, "claude-plain")
	pane := settledPane(t, m, sess.ID, "Try ")
	writeHookStatus(t, m, sess.ID, status.Finished)
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, sess.ID, "rebase on main")
	rowGoesUnreadable(t, m, sess.ID)
	// The hooks answer once the send is claimed, with a report stamped for a
	// conversation the row never held.
	answered, stop := make(chan struct{}), make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if msg, err := m.store.Message(id, sender); err == nil && !msg.ClaimedAt.IsZero() {
				_ = os.WriteFile(m.hooks.StatusFile(sess.ID), []byte("working conv-z 7"), 0o644)
				close(answered)
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	_, err := m.poller.maybeDeliverInbox(sess, pane, status.Idle, true)
	close(stop)
	select {
	case <-answered:
	case <-time.After(time.Second):
		t.Fatalf("the send was never claimed, so the hooks answered nothing: %v", err)
	}
	if err == nil || !strings.Contains(err.Error(), "could not read "+sess.Name+"'s row") {
		t.Fatalf("a send whose row could not be read returned %v", err)
	}
	if msg := messageReadDirectly(t, m, sender, id); msg.SubmittedAt.IsZero() || !msg.UnsubmittedAt.IsZero() || !msg.DroppedAt.IsZero() {
		t.Fatalf("the send reads %+v while its row cannot be read", msg)
	}
}

// rowGoesUnreadable puts a value into the session's launch time that cannot
// be read as one, so reading its row fails while every other query, and
// every write, still works.
func rowGoesUnreadable(t *testing.T, m *harness, id string) {
	t.Helper()
	rawSQL(t, m.dbPath, "UPDATE sessions SET agent_launched_at = 'away' WHERE id = '"+id+"';")
	t.Cleanup(func() {
		rawSQL(t, m.dbPath, "UPDATE sessions SET agent_launched_at = 0 WHERE id = '"+id+"';")
	})
}

// messageReadDirectly is the message as the inbox's own table holds it, read
// without the session's row.
func messageReadDirectly(t *testing.T, m *harness, senderID string, id int64) store.InboxMessage {
	t.Helper()
	msg, err := m.store.Message(id, senderID)
	testenv.Must(t, err)
	return msg
}

// A revived row takes a new launch, and the reporter of the launch it
// replaced can write once more after it. The wait after a send goes by the
// row as it stands, not by the copy the pass began with, which may still
// hold the replaced launch.
func TestASendIsNotAnsweredByTheLaunchTheRowHasLeft(t *testing.T) {
	m := buildModel(t)
	m.poller.statusSources["claude"] = hooks.StatusSourceClaude
	replaced := time.Now()
	snapshot := store.Session{ID: uuid.NewString()[:8], Name: "worker", Tool: "claude", AgentSessionID: "conv-a", AgentLaunchedAt: replaced}
	row := snapshot
	row.AgentLaunchedAt = replaced.Add(time.Minute)
	testenv.Must(t, m.store.CreateSession(row))
	// A revive binds the row to its new launch; creating it writes none.
	testenv.Must(t, m.store.SetAgentLaunchedAt(row.ID, row.AgentLaunchedAt))
	writeHookStatus(t, m, row.ID, "working conv-a "+strconv.FormatInt(store.LaunchStamp(replaced), 10))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if got, reported, err := m.poller.awaitSubmitReport(ctx, snapshot, hooks.Report{}); err != nil || reported {
		t.Fatalf("a report stamped with the replaced launch answered the send: %+v, %v, %v", got, reported, err)
	}
}

// The settlement of a submitted message goes by the row as it stands too: a
// report from the launch the row has left confirms nothing.
func TestASubmittedMessageIsNotConfirmedByTheLaunchTheRowHasLeft(t *testing.T) {
	m := buildModel(t)
	m.poller.statusSources["claude"] = hooks.StatusSourceClaude
	replaced := time.Now()
	snapshot := store.Session{ID: uuid.NewString()[:8], Name: "worker", Tool: "claude", Cwd: t.TempDir(), AgentSessionID: "conv-a", AgentLaunchedAt: replaced}
	row := snapshot
	row.AgentLaunchedAt = replaced.Add(time.Minute)
	testenv.Must(t, m.store.CreateSession(row))
	// A revive binds the row to its new launch; creating it writes none.
	testenv.Must(t, m.store.SetAgentLaunchedAt(row.ID, row.AgentLaunchedAt))
	sender := senderSession(t, m)
	id := sendFrom(t, m, sender, row.ID, "rebase on main")
	if claimed, err := m.store.ClaimMessage(id, time.Now()); err != nil || !claimed {
		t.Fatalf("ClaimMessage: %v, %v", claimed, err)
	}
	testenv.Must(t, m.store.MarkSubmitted(id, time.Now()))
	msg, err := m.store.Message(id, sender)
	testenv.Must(t, err)
	writeHookStatus(t, m, row.ID, "working conv-a "+strconv.FormatInt(store.LaunchStamp(replaced), 10))

	if err := m.poller.settleSubmit(snapshot, msg, status.Finished, true); err == nil {
		t.Fatal("a report stamped with the replaced launch confirmed the message")
	}
	if state := messageStatus(t, m, sender, id).State; state != "unsubmitted" {
		t.Fatalf("the message reads %q after a session at rest with no report of its own", state)
	}
}
