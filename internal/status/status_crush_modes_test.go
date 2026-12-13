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
		if draft, ok := engine.InputDraft("crush", crushFrame(t, frame)); ok || draft != "" {
			t.Fatalf("%s draft = %q %v", frame, draft, ok)
		}
	}
	for _, hint := range []string{
		"   > Hang on...",
		"   ! Run a shell command",
		"   ! Run in a private terminal the agent can't see",
	} {
		if draft, ok := engine.InputDraft("crush", hint); ok || draft != "" {
			t.Fatalf("%q draft = %q %v", hint, draft, ok)
		}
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
