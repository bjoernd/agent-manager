package status

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func crushFrame(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "crush", "1.0.0", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestCrushPanes(t *testing.T) {
	engine := defaultEngine(t)
	for _, tc := range []struct{ frame, want string }{
		{"startup", Idle},
		{"idle", Idle},
		{"idle-narrow", Idle},
		{"draft", Idle},
		{"working", Working},
		{"approval", Waiting},
		{"picker", Waiting},
		{"model-picker", Waiting},
		{"commands", Waiting},
		{"finished", Finished},
		{"resumed", Idle},
	} {
		t.Run(tc.frame, func(t *testing.T) {
			if got, _ := engine.Match("crush", crushFrame(t, tc.frame)); got != tc.want {
				t.Fatalf("Match(%s) = %q want %q", tc.frame, got, tc.want)
			}
		})
	}
}

func TestCrushDialogsHoldTyping(t *testing.T) {
	engine := defaultEngine(t)
	for frame, want := range map[string]string{"approval": Waiting, "picker": Waiting, "model-picker": Waiting, "commands": Waiting, "working": Working, "idle": "", "finished": "", "resumed": ""} {
		if got := engine.TypingHold("crush", crushFrame(t, frame)); got != want {
			t.Fatalf("TypingHold(%s) = %q want %q", frame, got, want)
		}
	}
}

func TestCrushDialogControlsBehindComposerBorder(t *testing.T) {
	engine := defaultEngine(t)
	pane := crushFrame(t, "model-picker")
	pane = strings.Replace(pane, "   > Ready!", "   > │ DeepSeek V4.1 Flash 1017", 1)
	beforeControls := pane
	pane = strings.Replace(pane, "                                  │ enter confirm", " ::: │ enter confirm", 1)
	if pane == beforeControls {
		t.Fatal("composer-border replacement did not change the fixture")
	}
	if got, _ := engine.Match("crush", pane); got != Waiting {
		t.Fatalf("dialog controls behind composer border = %q want waiting", got)
	}
}

func TestCrushComposer(t *testing.T) {
	engine := defaultEngine(t)
	for _, frame := range []string{"idle", "finished", "working", "resumed"} {
		if draft, ok := engine.InputDraft("crush", crushFrame(t, frame)); ok || draft != "" {
			t.Fatalf("%s draft = %q %v", frame, draft, ok)
		}
	}
	if draft, ok := engine.InputDraft("crush", crushFrame(t, "draft")); !ok || draft != "draft text not sent" {
		t.Fatalf("draft = %q %v", draft, ok)
	}
	if echoed, ok := engine.LastUserEcho("crush", crushFrame(t, "finished")); !ok || echoed != "Reply with exactly CRUSH_FIXTURE_OK and nothing else." {
		t.Fatalf("echo = %q %v", echoed, ok)
	}
	if got, _, ok := engine.LastMessage("crush", crushFrame(t, "finished")); !ok || got != "CRUSH_FIXTURE_OK" {
		t.Fatalf("LastMessage = %q %v", got, ok)
	}
}

func TestCrushClosedTurnEndsOnItsReply(t *testing.T) {
	engine := defaultEngine(t)
	finished := crushFrame(t, "finished")
	region, ok := engine.ActivityRegion("crush", finished)
	if !ok {
		t.Fatal("no activity region at the idle composer")
	}
	if got := engine.TurnEndedState("crush", region); got != Finished {
		t.Fatalf("TurnEndedState = %q want finished", got)
	}
	asked := strings.Replace(region, "   CRUSH_FIXTURE_OK", "   Should I inspect the index?", 1)
	if got := engine.TurnEndedState("crush", asked); got != Waiting {
		t.Fatalf("TurnEndedState after a question = %q want waiting", got)
	}
	moved := strings.Replace(region, "in 3s", "in 4s", 1)
	if engine.RegionContent("crush", moved) != engine.RegionContent("crush", region) {
		t.Fatal("a moved turn timer changed the region content")
	}
}

func TestCrushPromptNamingPermissionDialogDoesNotWait(t *testing.T) {
	engine := defaultEngine(t)
	working := crushFrame(t, "working")
	pane := strings.Replace(working, "Write a detailed 1000 word explanation of database indexing.", "Explain │ Permission Required", 1)
	if got, _ := engine.Match("crush", pane); got != Working {
		t.Fatalf("echoed permission wording = %q want working", got)
	}
}

func TestCrushEchoedPromptDoesNotMatchWorkingSpinner(t *testing.T) {
	engine := defaultEngine(t)
	resting := strings.Replace(crushFrame(t, "resumed"), "se the bash tool to run touch crush-permission-probe, then stop.", "Task 1s", 1)
	if !strings.Contains(resting, " │ Task 1s") {
		t.Fatal("echo replacement did not change the fixture")
	}
	if got, _ := engine.Match("crush", resting); got != Idle {
		t.Fatalf("echoed Task 1s = %q want idle", got)
	}
	if got := engine.TypingHold("crush", resting); got != "" {
		t.Fatalf("echoed Task 1s typing hold = %q want none", got)
	}
	quotedSpinner := strings.Replace(crushFrame(t, "resumed"), "se the bash tool to run touch crush-permission-probe, then stop.", "BD€aB8AC0d%%%f£ Thinking 10s", 1)
	if got, _ := engine.Match("crush", quotedSpinner); got != Idle {
		t.Fatalf("echoed spinner = %q want idle", got)
	}
	for _, spinner := range []string{
		"   BD€aB8AC0d%%%f£ Summarizing 4s",
		" ▌ BD€aB8AC0d%%%f£ Running 2s",
	} {
		pane := strings.Replace(crushFrame(t, "working"), "   BD€aB8AC0d%%%f£ Thinking 10s", spinner, 1)
		if got, _ := engine.Match("crush", pane); got != Working {
			t.Fatalf("spinner %q = %q want working", spinner, got)
		}
		if got := engine.TypingHold("crush", pane); got != Working {
			t.Fatalf("spinner %q typing hold = %q want working", spinner, got)
		}
	}
}

func TestCrushQuotedDialogsAndBusyFooterStayFinished(t *testing.T) {
	engine := defaultEngine(t)
	finished := crushFrame(t, "finished")
	for _, quote := range []string{
		"   │ Permission Required\n   │ Allow      Allow for Session      Deny\n   │ ←/→ choose • enter confirm • esc deny",
		"   ▼ NORMAL   esc cancel • tab focus chat",
		"   │ enter open • esc exit • ↑/↓ choose • ctrl+r rename • ctrl+x delete",
	} {
		pane := strings.Replace(finished, "CRUSH_FIXTURE_OK", quote, 1)
		if got, _ := engine.Match("crush", pane); got != Finished {
			t.Fatalf("quote %q = %q want finished", quote, got)
		}
		if got := engine.TypingHold("crush", pane); got != "" {
			t.Fatalf("quoted typing hold = %q want none", got)
		}
	}
}
