package status

import (
	"strings"
	"testing"
)

func TestCrushPermissionModePanes(t *testing.T) {
	engine := defaultEngine(t)
	for _, tc := range []struct{ frame, want string }{
		{"working-yolo", Working},
		{"working-sysadmin", Working},
		{"working-plan", Working},
		{"mode-menu", Waiting},
		{"rename", Waiting},
		{"question", Waiting},
		{"onboarding", Waiting},
		{"api-key", Waiting},
		{"oauth", Waiting},
		{"oauth-success", Waiting},
		// aws-sso and mcp-auth-next are typed from the dialogs' source rather
		// than captured: an SSO sign-in and a queue of MCP servers waiting on
		// OAuth were not run for the 1.1.0 captures. 1.1.0 leaves both
		// dialogs' code as 1.0.0 had it.
		{"aws-sso", Waiting},
		{"mcp-auth-next", Waiting},
		{"file-picker", Waiting},
	} {
		t.Run(tc.frame, func(t *testing.T) {
			pane := crushFrame(t, tc.frame)
			if got, _ := engine.Match("crush", pane); got != tc.want {
				t.Fatalf("Match(%s) = %q want %q", tc.frame, got, tc.want)
			}
			if got := engine.TypingHold("crush", pane); got != tc.want {
				t.Fatalf("TypingHold(%s) = %q want %q", tc.frame, got, tc.want)
			}
		})
	}
}

func TestCrushPermissionModePlaceholdersAreNotDrafts(t *testing.T) {
	engine := defaultEngine(t)
	for _, frame := range []string{"working-yolo", "working-sysadmin", "working-plan"} {
		pane := crushFrame(t, frame)
		if draft, ok := engine.InputDraft("crush", pane); ok || draft != "" {
			t.Fatalf("%s draft = %q %v", frame, draft, ok)
		}
		rows := strings.Split(strings.TrimRight(pane, "\n"), "\n")
		caretY := len(rows) - 1
		for ; caretY >= 0; caretY-- {
			if _, ok := engine.InputPrefix("crush", rows[caretY]); ok {
				break
			}
		}
		if ComposerHoldsDraft(engine, "crush", pane, caretY) {
			t.Fatalf("%s ComposerHoldsDraft = true want false", frame)
		}
	}
}

func TestCrushAmbiguousOrShellModeComposerTextHoldsDelivery(t *testing.T) {
	engine := defaultEngine(t)
	for _, tc := range []struct {
		name string
		row  string
		want string
	}{
		{"ready prefix with spaced draft", "   > Ready!  please wait", "Ready!  please wait"},
		{"yolo prefix with spaced draft", "  !  Go crazy  with benchmarks", "Go crazy  with benchmarks"},
		{"plan prefix with spaced draft", "  ⏸  Let's plan    the refactor", "Let's plan    the refactor"},
		{"compaction wording as draft", "   > Hang on...", "Hang on..."},
		{"compaction wording with spaced draft", "   > Hang on...  please wait", "Hang on...  please wait"},
		{"bang shell mode holds delivery", "  !  Run a shell command", "Run a shell command"},
		{"private bang shell mode holds delivery", "  !  Run in a private terminal the agent can't see", "Run in a private terminal the agent can't see"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if draft, ok := engine.InputDraft("crush", tc.row); !ok || draft != tc.want {
				t.Fatalf("InputDraft = %q, %v want %q, true", draft, ok, tc.want)
			}
			if !ComposerHoldsDraft(engine, "crush", tc.row, 0) {
				t.Fatalf("ComposerHoldsDraft(%q) = false want true", tc.row)
			}
		})
	}
}

func TestCrushSecondCancellationStaysWorking(t *testing.T) {
	engine := defaultEngine(t)
	pane := strings.Replace(crushFrame(t, "working-yolo"), "esc cancel", "esc press again to cancel", 1)
	if got, _ := engine.Match("crush", pane); got != Working {
		t.Fatalf("Match(second cancellation) = %q want working", got)
	}
	if got := engine.TypingHold("crush", pane); got != Working {
		t.Fatalf("TypingHold(second cancellation) = %q want working", got)
	}
}

func TestCrushNoColorPermissionModePlaceholder(t *testing.T) {
	engine := defaultEngine(t)
	pane := crushFrame(t, "working-yolo-no-color")
	if got, _ := engine.Match("crush", pane); got != Working {
		t.Fatalf("Match(no-color YOLO) = %q want working", got)
	}
	if draft, ok := engine.InputDraft("crush", pane); ok || draft != "" {
		t.Fatalf("no-color YOLO draft = %q %v", draft, ok)
	}
}

func TestCrushWorkingNotificationStaysWorking(t *testing.T) {
	engine := defaultEngine(t)
	pane := crushFrame(t, "working-notice")
	if got, _ := engine.Match("crush", pane); got != Working {
		t.Fatalf("Match(notification) = %q want working", got)
	}
	if got := engine.TypingHold("crush", pane); got != Working {
		t.Fatalf("TypingHold(notification) = %q want working", got)
	}
}
