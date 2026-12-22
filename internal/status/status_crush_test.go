package status

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func crushFrame(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "crush", "1.1.0", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// crushFrameReplying returns the finished frame with its reply row replaced
// by rows, so a test places rows where the reply was. The frame's marker
// also appears in the prompt's echo and in the reasoning, which stay.
func crushFrameReplying(t *testing.T, rows string) string {
	t.Helper()
	finished := crushFrame(t, "finished")
	const reply = "\n   CRUSH_FIXTURE_OK\n"
	if got := strings.Count(finished, reply); got != 1 {
		t.Fatalf("the finished frame has %d reply rows standing alone, want 1", got)
	}
	pane := strings.Replace(finished, reply, "\n"+rows+"\n", 1)
	if strings.Contains(pane, reply) {
		t.Fatal("the reply row is still in the frame")
	}
	return pane
}

func TestCrushPanes(t *testing.T) {
	engine := defaultEngine(t)
	for _, tc := range []struct{ frame, want string }{
		{"startup", Idle},
		{"idle", Idle},
		{"idle-narrow", Idle},
		{"draft", Idle},
		{"working", Working},
		{"working-focused", Working},
		{"working-running", Working},
		{"approval", Waiting},
		{"picker", Waiting},
		{"model-picker", Waiting},
		{"commands", Waiting},
		{"attachments", Waiting},
		{"oauth", Waiting},
		{"oauth-session", Waiting},
		{"oauth-browser", Waiting},
		{"oauth-success", Waiting},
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
	for frame, want := range map[string]string{"approval": Waiting, "picker": Waiting, "model-picker": Waiting, "commands": Waiting, "working": Working, "working-focused": Working, "working-running": Working, "attachments": Waiting, "oauth-session": Waiting, "oauth-browser": Waiting, "idle": "", "finished": "", "resumed": ""} {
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
	// The dialog's last row lands on a composer continuation row: the
	// marker shows through to the left of a wall that keeps its column.
	controls := "                                  │ enter confirm"
	pane = strings.Replace(pane, controls, " :::"+strings.Repeat(" ", 30)+"│ enter confirm", 1)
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

// crushSpinnerRow is the working row of a captured pane: the scramble
// characters, the label and the elapsed time, as wide as the pane drew it.
func crushSpinnerRow(t *testing.T, pane string) string {
	t.Helper()
	row := regexp.MustCompile(`(?m)^[^\n]*\S{10,} Thinking \d+s[^\n]*$`).FindString(pane)
	if row == "" {
		t.Fatal("no spinner row in the capture")
	}
	return row
}

func TestCrushEchoedPromptDoesNotMatchWorkingSpinner(t *testing.T) {
	engine := defaultEngine(t)
	echo := "Write a detailed 2000 word explanation of garbage collection."
	for _, text := range []string{"Task 1s", "Running 12s...", "10_DCd!FD(2b!_F Thinking 11s"} {
		resting := strings.Replace(crushFrame(t, "resumed"), echo, text, 1)
		if !strings.Contains(resting, " │ "+text) {
			t.Fatalf("replacing the echo with %q did not change the fixture", text)
		}
		if got, _ := engine.Match("crush", resting); got != Idle {
			t.Fatalf("echoed %q = %q want idle", text, got)
		}
		if got := engine.TypingHold("crush", resting); got != "" {
			t.Fatalf("echoed %q typing hold = %q want none", text, got)
		}
	}
	working := crushFrame(t, "working")
	spinner := crushSpinnerRow(t, working)
	for _, row := range []string{
		"   10_DCd!FD(2b!_F Summarizing 4s",
		" ▌ 10_DCd!FD(2b!_F Running 2s",
		"   Running 1m 20s...",
	} {
		pane := strings.Replace(working, spinner, row, 1)
		if pane == working {
			t.Fatalf("spinner %q did not replace %q", row, spinner)
		}
		if got, _ := engine.Match("crush", pane); got != Working {
			t.Fatalf("spinner %q = %q want working", row, got)
		}
		if got := engine.TypingHold("crush", pane); got != Working {
			t.Fatalf("spinner %q typing hold = %q want working", row, got)
		}
	}
}

func TestCrushQuotedDialogsAndBusyFooterStayFinished(t *testing.T) {
	engine := defaultEngine(t)
	for _, quote := range []string{
		"   │ Permission Required\n   │ Allow      Allow for Session      Deny\n   │ ←/→ choose • enter confirm • esc deny",
		"   ▼ NORMAL   esc cancel • tab focus chat",
		"   │ enter open • esc exit • ↑/↓ choose • ctrl+r rename • ctrl+x delete",
		"   ▼ NORMAL   ←/→ choose • enter preview • del remove • esc back to typing",
		" enter copy & open • esc cancel • c copy code …",
		"   Running 11s...",
	} {
		pane := crushFrameReplying(t, quote)
		if got, _ := engine.Match("crush", pane); got != Finished {
			t.Fatalf("quote %q = %q want finished", quote, got)
		}
		if got := engine.TypingHold("crush", pane); got != "" {
			t.Fatalf("quoted typing hold = %q want none", got)
		}
	}
}

// A dialog box drawn over the transcript waits on the user, so the box's
// rows are read before the turn's when the turn's end comes directly
// under it. A reply can print the lower rows of a box, so a box with no
// top border is no dialog, and the turn's own rows decide.
func TestCrushDialogBoxIsReadAboveTheNewestTurnEnd(t *testing.T) {
	engine := defaultEngine(t)
	renamed := crushFrame(t, "rename")
	if got, _ := engine.Match("crush", renamed); got != Waiting {
		t.Fatalf("rename dialog above the turn's end = %q want waiting", got)
	}
	// The turn's end comes directly under these rows, as it does under the
	// dialog above, so only the missing top border keeps the controls from
	// being read as the dialog, and the turn reads as it does without them.
	finished := crushFrame(t, "finished")
	const ends = "   ◇ GLM-5.4 via Z.AI in 3s • 17:24"
	at := strings.Index(finished, ends)
	if at < 0 {
		t.Fatal("the finished frame has no turn's end to set rows above")
	}
	lower := finished[:at] + "   │ tally │\n   │ enter confirm • esc cancel │\n   ╰────────────────────────────╯\n" + finished[at:]
	if got, _ := engine.Match("crush", lower); got != Finished {
		t.Fatalf("a box's lower rows above the turn's end = %q want finished", got)
	}
	if got := engine.TypingHold("crush", lower); got != "" {
		t.Fatalf("typing hold for a box's lower rows = %q want none", got)
	}
	// Rows a reply printed before the turn's end are no dialog: a reply is
	// set apart from the turn's end by a blank row, and a border too short
	// for a dialog box closes nothing.
	for _, printed := range []string{
		"│ tally │\n   ╰──────╯",
		"│ enter confirm • esc cancel │\n   ╰────────────────────────────╯",
	} {
		reply := crushFrameReplying(t, printed)
		if got, _ := engine.Match("crush", reply); got != Finished {
			t.Fatalf("rows a reply printed (%q) = %q want finished", printed, got)
		}
		if got := engine.TypingHold("crush", reply); got != "" {
			t.Fatalf("rows a reply printed (%q) typing hold = %q want none", printed, got)
		}
	}
}

// A joined emoji in the transcript text beside a dialog is one cell wide,
// as the box's borders measure it. Counted rune by rune it moves the wall,
// and the dialog is not read.
func TestCrushDialogIsReadBesideAJoinedEmoji(t *testing.T) {
	engine := defaultEngine(t)
	renamed := crushFrame(t, "rename")
	beside := strings.Replace(renamed, "   Done. ", "   ❤️ne. ", 1)
	if beside == renamed {
		t.Fatal("the fixture has no room for the emoji")
	}
	if got, _ := engine.Match("crush", beside); got != Waiting {
		t.Fatalf("rename dialog beside a joined emoji = %q want waiting", got)
	}
	if got := engine.TypingHold("crush", beside); got != Waiting {
		t.Fatalf("typing hold beside a joined emoji = %q want waiting", got)
	}
}

// A reply that quotes a whole dialog box is no dialog. The overlay meets
// the line that ends the turn with no row between, while a reply is set
// apart from its footer by a blank row, and a box it printed earlier has
// the rest of the reply below it.
func TestCrushQuotedDialogBoxIsNotADialog(t *testing.T) {
	engine := defaultEngine(t)
	box := "   ╭────────────────────────────╮\n   │ enter confirm • esc cancel │\n   ╰────────────────────────────╯"
	for name, quote := range map[string]string{
		"at the end of the reply": box,
		"inside a code block":     "   ```\n     ╭────────────────────────────╮\n     │ enter confirm • esc cancel │\n     ╰────────────────────────────╯\n   ```",
		"with the reply below it": box + "\n\n   And then the reply goes on.",
	} {
		pane := crushFrameReplying(t, quote)
		if got, _ := engine.Match("crush", pane); got != Finished {
			t.Errorf("%s: Match = %q want finished", name, got)
		}
		if got := engine.TypingHold("crush", pane); got != "" {
			t.Errorf("%s: typing hold = %q want none", name, got)
		}
	}
}

// A prompt is echoed above the composer behind Crush's own bar. Wording
// that reproduces a dialog's controls or its title stays a prompt.
func TestCrushEchoedDialogWordingDoesNotWait(t *testing.T) {
	engine := defaultEngine(t)
	working := crushFrame(t, "working")
	echo := " │ Write a detailed 1000 word explanation of database indexing."
	for _, rows := range []string{
		" │ enter confirm • esc cancel",
		" │ enter copy & open • esc cancel",
		" │ Explain │ Permission Required\n │ then │ Tool bash\n │ in a prompt",
	} {
		pane := strings.Replace(working, echo, rows, 1)
		if pane == working {
			t.Fatalf("replacing the echo with %q did not change the fixture", rows)
		}
		if got, _ := engine.Match("crush", pane); got != Working {
			t.Fatalf("echo %q = %q want working", rows, got)
		}
		if got := engine.TypingHold("crush", pane); got != Working {
			t.Fatalf("echo %q typing hold = %q want working", rows, got)
		}
	}
}
