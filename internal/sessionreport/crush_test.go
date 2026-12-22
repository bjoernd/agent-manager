package sessionreport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/mcpreg"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

// A lock another writer holds for the whole wait leaves the agent unwired:
// the launch then starts it as it ran before this wiring existed.
func TestApplyCrushAnswersAHeldLockWithATimeout(t *testing.T) {
	saved := LockWait
	LockWait = 30 * time.Millisecond
	t.Cleanup(func() { LockWait = saved })
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	unlock, err := atomicfile.Lock(context.Background(), path)
	testenv.Must(t, err)
	defer func() { testenv.Must(t, unlock()) }()

	target := Target{Exe: "/opt/bin/agent-manager", Cwd: t.TempDir()}
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	var timedOut *LockTimeout
	if _, err := Apply("crush", target, "crush", env); !errors.As(err, &timedOut) || timedOut.Tool != "crush" {
		t.Fatalf("Apply error = %v, want a lock timeout for crush", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a held lock's crushrc was written: %v", err)
	}
}

func TestApplyCrushWritesConversationHooks(t *testing.T) {
	cwd := t.TempDir()
	config := t.TempDir()
	target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	command, err := Apply("crush", target, "crush", env)
	if err != nil {
		t.Fatal(err)
	}
	if command != "crush" {
		t.Fatalf("command = %q", command)
	}
	path := filepath.Join(config, "crushrc")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"SessionStart", "TurnStart"} {
		state := "idle"
		if event == "TurnStart" {
			state = "working"
		}
		want := "hook add " + event + " --name agent-manager --command 'exec '\"'\"'/opt/bin/agent-manager'\"'\"' track-conversation --tool crush --key session_id --spawned --state " + state + " --state-event start'"
		if !strings.Contains(string(data), want) {
			t.Errorf("crushrc lacks %q: %q", want, data)
		}
	}
	for _, tc := range []struct{ event, state string }{
		{"TurnEnd", "finished"},
		{"StopFailure", "errored"},
		{"Interrupt", "idle"},
	} {
		want := "hook add " + tc.event + " --name agent-manager --command 'exec '\"'\"'/opt/bin/agent-manager'\"'\"' track-conversation --tool crush --key session_id --spawned --state " + tc.state + " --state-event end'"
		if !strings.Contains(string(data), want) {
			t.Errorf("crushrc lacks %q: %q", want, data)
		}
	}
	if !strings.Contains(string(data), "hook add SessionEnd --name agent-manager --command 'rm -f \"${AGENT_MANAGER_STATUS_FILE}\"'") {
		t.Fatalf("crushrc lacks SessionEnd cleanup: %q", data)
	}
	if !strings.Contains(string(data), "# Begin agent-manager conversation reporting") {
		t.Fatalf("crushrc has no managed reporting block: %q", data)
	}
	if _, err := Apply("crush", target, "crush", env); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Fatalf("second launch changed crushrc:\n%s\nwant:\n%s", again, data)
	}
}

func TestApplyCrushPreservesManualMCPAndUnrelatedHooks(t *testing.T) {
	cwd := t.TempDir()
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp\nhook add PostToolUse --name other --command other\n"
	if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	originalMode := originalInfo.Mode().Perm()
	target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	if _, err := Apply("crush", target, "crush", env); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.HasPrefix(text, original) {
		t.Fatalf("unrelated config changed: %q", text)
	}
	if !strings.Contains(text, "hook add SessionStart --name agent-manager") || !strings.Contains(text, "hook add TurnStart --name agent-manager") {
		t.Fatalf("manual MCP blocked conversation reporting: %q", text)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != originalMode {
		t.Fatalf("crushrc mode = %o want %o", info.Mode().Perm(), originalMode)
	}
}

func TestApplyCrushResolvesRelativeConfigInTheSessionDirectory(t *testing.T) {
	cwd := t.TempDir()
	managerCwd := t.TempDir()
	t.Chdir(managerCwd)
	target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": "relative-config"}
	if _, err := Apply("crush", target, "crush", env); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cwd, "relative-config", "crushrc")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(managerCwd, "relative-config", "crushrc")); !os.IsNotExist(err) {
		t.Fatalf("reporting wrote under the manager cwd: %v", err)
	}
}

func TestApplyCrushResolvesRelativeHomeInTheSessionDirectory(t *testing.T) {
	t.Setenv("CRUSH_GLOBAL_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	cwd := t.TempDir()
	managerCwd := t.TempDir()
	t.Chdir(managerCwd)
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
	env := map[string]string{homeVariable: "relative-home"}
	if _, err := Apply("crush", target, "crush", env); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cwd, "relative-home", ".config", "crush", "crushrc")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(managerCwd, "relative-home", ".config", "crush", "crushrc")); !os.IsNotExist(err) {
		t.Fatalf("reporting wrote under the manager cwd: %v", err)
	}
}

func TestApplyCrushUpdatesOnlyItsReportingBlock(t *testing.T) {
	cwd := t.TempDir()
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := `export CRUSH_TEST_KEEP=yes
# Begin agent-manager conversation reporting
hook add SessionStart --name agent-manager --command old
# End agent-manager conversation reporting
hook add PostToolUse --name other --command other
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	if _, err := Apply("crush", target, "crush", env); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "export CRUSH_TEST_KEEP=yes\n") || !strings.Contains(text, "\nhook add PostToolUse --name other --command other\n") {
		t.Fatalf("unrelated configuration changed: %q", text)
	}
	if strings.Contains(text, "--command old") || strings.Count(text, "hook add SessionStart --name agent-manager") != 1 {
		t.Fatalf("managed reporting block was not replaced: %q", text)
	}
}

func TestCrushConfigWritesDoNotDropEitherBlock(t *testing.T) {
	for range 20 {
		cwd := t.TempDir()
		config := t.TempDir()
		target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
		envA := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
		envB := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := mcpreg.Apply("crush", target.Exe, t.TempDir(), "crush", envA, cwd); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := Apply("crush", target, "crush", envB); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		data, err := os.ReadFile(filepath.Join(config, "crushrc"))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if strings.Count(text, "mcp add agent-manager") != 1 || strings.Count(text, "hook add SessionStart --name agent-manager") != 1 || strings.Count(text, "hook add TurnStart --name agent-manager") != 1 {
			t.Fatalf("concurrent writers lost configuration: %q", text)
		}
	}
}

// A marker quoted inside another line is the user's text, an example in a
// comment, not an edge of the managed block.
func TestApplyCrushLeavesMarkerTextInsideOtherLinesAlone(t *testing.T) {
	cwd := t.TempDir()
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "# Example: # Begin agent-manager conversation reporting\nexport CRUSH_TEST_KEEP=yes\n# Example: # End agent-manager conversation reporting\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	if _, err := Apply("crush", target, "crush", env); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.HasPrefix(text, original) {
		t.Fatalf("unrelated configuration changed: %q", text)
	}
	block := text[len(original):]
	if !strings.HasPrefix(block, "# Begin agent-manager conversation reporting\n") || !strings.HasSuffix(block, "# End agent-manager conversation reporting\n") {
		t.Fatalf("managed block = %q, want one appended after the user's lines", block)
	}
}

func TestApplyCrushRefusesBrokenReportingMarkers(t *testing.T) {
	for _, original := range []string{
		"# Begin agent-manager conversation reporting\nhook add SessionStart --name agent-manager --command old\n",
		"# Example: # Begin agent-manager conversation reporting\n# End agent-manager conversation reporting\n",
	} {
		cwd := t.TempDir()
		config := t.TempDir()
		path := filepath.Join(config, "crushrc")
		if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		target := Target{Exe: "/opt/bin/agent-manager", Cwd: cwd}
		_, err := Apply("crush", target, "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config})
		if err == nil || !strings.Contains(err.Error(), "conversation reporting") {
			t.Fatalf("%q: err = %v", original, err)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(data) != original {
			t.Fatalf("%q: broken configuration changed: %q", original, data)
		}
	}
}

// Registering the MCP server is the launch's decision. A launch that
// registers writes the declaration itself, so reporting writes its hooks
// and nothing else: a launch with MCP off leaves the tool without it.
func TestApplyCrushLeavesMCPRegistrationToTheLaunch(t *testing.T) {
	config := t.TempDir()
	target := Target{Exe: "/opt/bin/agent-manager", Cwd: t.TempDir()}
	if _, err := Apply("crush", target, "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(config, "crushrc"))
	if err != nil {
		t.Fatal(err)
	}
	if text := string(data); !strings.Contains(text, "hook add SessionStart --name agent-manager") || strings.Contains(text, "mcp add") {
		t.Fatalf("reporting wrote %q", text)
	}
}
