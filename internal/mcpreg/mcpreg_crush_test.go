package mcpreg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

// A lock another writer holds for the whole registration is the deadline a
// CLI that stops answering hits: the session can start without the tools,
// and the next launch tries again.
func TestApplyCrushAnswersAHeldLockWithATimeout(t *testing.T) {
	shortenRegistrationTimeout(t, 30*time.Millisecond)
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	unlock, err := atomicfile.Lock(context.Background(), path)
	testenv.Must(t, err)
	defer func() { testenv.Must(t, unlock()) }()

	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	var timedOut *TimeoutError
	if _, err := Apply("crush", "/opt/bin/agent-manager", t.TempDir(), "crush", env, t.TempDir()); !errors.As(err, &timedOut) || timedOut.Tool != "crush" {
		t.Fatalf("Apply error = %v, want a registration timeout for crush", err)
	}
	if env["CRUSH_CLIENT_SERVER"] != "" {
		t.Fatalf("a launch without the registration was given the dedicated backend: %q", env["CRUSH_CLIENT_SERVER"])
	}
}

func TestApplyCrushRegistersInCrushrcWithTheLaunchSession(t *testing.T) {
	config := t.TempDir()
	env := map[string]string{
		"CRUSH_GLOBAL_CONFIG": config,
		hooks.EnvSessionID:    "sess-abcd",
	}
	command, err := Apply("crush", "/opt/bin/agent-manager", t.TempDir(), "crush", env, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if command != "crush" {
		t.Fatalf("command = %q", command)
	}
	if env[hooks.EnvSessionID] != "sess-abcd" || env["CRUSH_CLIENT_SERVER"] != "0" {
		t.Fatalf("env = %v", env)
	}
	path := filepath.Join(config, "crushrc")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "mcp add agent-manager --type stdio --command '/opt/bin/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\""
	if !strings.Contains(string(data), want) {
		t.Fatalf("crushrc = %q, want entry %q", data, want)
	}
	if strings.Count(string(data), "mcp add agent-manager") != 1 {
		t.Fatalf("crushrc has duplicate registrations: %q", data)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("crushrc mode = %o", info.Mode().Perm())
		}
	}
	if _, err := Apply("crush", "/opt/bin/agent-manager", t.TempDir(), "crush", env, t.TempDir()); err != nil {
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

func TestApplyCrushUpdatesOnlyItsManagedBlock(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := `export CRUSH_TEST_KEEP=yes
# Begin agent-manager MCP registration
mcp add agent-manager --type stdio --command '/old/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"
# End agent-manager MCP registration
mcp add other --type stdio --command other
`
	if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	originalMode := originalInfo.Mode().Perm()
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", env, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "export CRUSH_TEST_KEEP=yes") || !strings.Contains(text, "mcp add other --type stdio --command other") {
		t.Fatalf("unrelated configuration changed: %q", text)
	}
	if strings.Contains(text, "/old/agent-manager") || !strings.Contains(text, "--command '/opt/agent-manager'") {
		t.Fatalf("managed entry was not updated: %q", text)
	}
	if strings.Count(text, "mcp add agent-manager") != 1 {
		t.Fatalf("crushrc has duplicate registrations: %q", text)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != originalMode {
		t.Fatalf("crushrc mode = %o want %o", info.Mode().Perm(), originalMode)
	}
}

func TestApplyCrushWritesThroughAConfigSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	config := t.TempDir()
	target := filepath.Join(t.TempDir(), "crushrc")
	if err := os.WriteFile(target, nil, 0o640); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config, "crushrc")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", env, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("crushrc symlink was replaced")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "--command '/opt/agent-manager'") {
		t.Fatalf("target = %q", data)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("target mode = %o", info.Mode().Perm())
	}
}

func TestApplyCrushRefusesBrokenManagedMarkers(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "# Begin agent-manager MCP registration\nmcp add agent-manager --command old\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "agent-manager MCP registration") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("broken configuration changed: %q", data)
	}
}

func TestApplyCrushLeavesAManualRegistrationAlone(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("manual registration changed: %q", data)
	}
}

func TestApplyCrushResolvesRelativeConfigInTheSessionDirectory(t *testing.T) {
	cwd := t.TempDir()
	managerCwd := t.TempDir()
	t.Chdir(managerCwd)
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": "relative-config"}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", env, cwd); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cwd, "relative-config", "crushrc")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(managerCwd, "relative-config", "crushrc")); !os.IsNotExist(err) {
		t.Fatalf("registration wrote under the manager cwd: %v", err)
	}
}

func TestApplyCrushRefusesADanglingConfigSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	config := t.TempDir()
	target := filepath.Join(t.TempDir(), "missing-crushrc")
	path := filepath.Join(config, "crushrc")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil {
		t.Fatal("a dangling crushrc symlink was replaced")
	}
	info, lstatErr := os.Lstat(path)
	if lstatErr != nil {
		t.Fatal(lstatErr)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("crushrc symlink was replaced")
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("dangling target was created: %v", statErr)
	}
}

func TestApplyCrushRefusesManualRegistrationWithoutSessionForwarding(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "AGENT_MANAGER_SESSION_ID") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("manual registration changed: %q", data)
	}
}

func TestApplyCrushRejectsManualRegistrationWithoutForwardingEvenWhenManagedBlockExists(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "# Begin agent-manager MCP registration\n" +
		"mcp add agent-manager --type stdio --command '/opt/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n" +
		"# End agent-manager MCP registration\n" +
		"mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "AGENT_MANAGER_SESSION_ID") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("configuration changed: %q", data)
	}
}

func TestApplyCrushRejectsDuplicateManualRegistration(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "# Begin agent-manager MCP registration\n" +
		"mcp add agent-manager --type stdio --command '/opt/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n" +
		"# End agent-manager MCP registration\n" +
		"mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "managed block") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("configuration changed: %q", data)
	}
}

func TestApplyCrushRejectsMultipleValidManualRegistrations(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	entry := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
	original := entry + entry
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("configuration changed: %q", data)
	}
}

func TestApplyCrushRejectsMultilineManualRegistrationWithoutForwarding(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager \\\n  --type stdio --command /opt/agent-manager --args mcp\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "AGENT_MANAGER_SESSION_ID") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("configuration changed: %q", data)
	}
}

func TestApplyCrushAcceptsMultilineManualRegistrationWithForwarding(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager \\\n  --type stdio --command /opt/agent-manager --args mcp \\\n  --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("valid multiline registration changed: %q", data)
	}
}

func TestApplyCrushRejectsLongerSessionVariableName(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID_OTHER \"${AGENT_MANAGER_SESSION_ID}\"\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "AGENT_MANAGER_SESSION_ID") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("configuration changed: %q", data)
	}
}

func TestApplyCrushRejectsUnterminatedQuotedSessionValue(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "AGENT_MANAGER_SESSION_ID") {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyCrushAcceptsSemicolonTerminatedManualRegistration(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\";\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("semicolon-terminated registration changed: %q", data)
	}
}

func TestApplyCrushRejectsACommentedSessionFlag(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp # --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "AGENT_MANAGER_SESSION_ID") {
		t.Fatalf("err = %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != original {
		t.Fatalf("configuration changed: %q", data)
	}
}

func TestApplyCrushAcceptsAQuotedPathWithASpaceAndAHash(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command '/opt/My #Tools/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("quoted executable path changed: %q", data)
	}
}

func TestApplyCrushDoesNotContinueACommentIntoARegistration(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "# a comment ending in \\\nmcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("registration after a comment changed: %q", data)
	}
}

func TestApplyCrushHandlesWhitespaceAroundManagedMarkers(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "  # Begin agent-manager MCP registration   \n" +
		"mcp add agent-manager --type stdio --command '/old/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n" +
		"\t# End agent-manager MCP registration\t\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "/old/agent-manager") || strings.Count(string(data), "mcp add agent-manager") != 1 {
		t.Fatalf("managed block was not replaced: %q", data)
	}
}

func TestCrushMCPBlockQuotesTheExecutableForBash(t *testing.T) {
	config := t.TempDir()
	if _, err := Apply("crush", "/opt/it's/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(config, "crushrc"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "--command '/opt/it'\"'\"'s/agent-manager'") {
		t.Fatalf("crushrc = %q", data)
	}
}

func TestApplyCrushSeesAQuotedServerName(t *testing.T) {
	forwarding := ` --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"`
	for _, tc := range []struct {
		name, entries, refuse string
	}{
		{name: "without forwarding", entries: "mcp add 'agent-manager' --type stdio --command /opt/agent-manager --args mcp\n", refuse: "AGENT_MANAGER_SESSION_ID"},
		{name: "with forwarding", entries: `mcp add "agent-manager"` + forwarding + "\n"},
		{name: "twice", entries: `mcp add "agent-manager"` + forwarding + "\n" + `mcp add 'agent-manager'` + forwarding + "\n", refuse: "multiple"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := t.TempDir()
			path := filepath.Join(config, "crushrc")
			testenv.Must(t, os.WriteFile(path, []byte(tc.entries), 0o600))
			_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
			if tc.refuse == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.refuse) {
				t.Fatalf("err = %v, want %q", err, tc.refuse)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tc.entries {
				t.Fatalf("configuration changed: %q", data)
			}
		})
	}
}

// applyCrushEntry writes entry as a directory's crushrc, applies the Crush
// registration, and answers the refusal it met, empty for none. The file
// must come through unchanged either way.
func applyCrushEntry(t *testing.T, entry string) string {
	t.Helper()
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	testenv.Must(t, os.WriteFile(path, []byte(entry), 0o600))
	refused := ""
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		refused = err.Error()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != entry {
		t.Fatalf("configuration changed: %q", data)
	}
	return refused
}

// A manual registration is read only in the form the manager writes, give
// or take quotes around the server name, a continuation, and what follows a
// command separator. Bash reads a line by rules a reader of this size cannot
// carry, and each attempt to read more of them took an entry that forwards
// nothing for one that does. A registration written any other way is
// refused, and the launch installs the managed block once its line is gone.
func TestApplyCrushReadsAManualRegistrationInItsOwnFormOnly(t *testing.T) {
	entry := `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"`
	for _, tc := range []struct {
		name, entry string
		// refused is the words the refusal carries, empty for an accepted entry.
		refused string
	}{
		{name: "the managed form", entry: entry + "\n"},
		{name: "single-quoted name", entry: `mcp add 'agent-manager' --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n"},
		{name: "double-quoted name", entry: `mcp add "agent-manager" --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n"},
		{name: "quoted path with an apostrophe", entry: `mcp add agent-manager --type stdio --command '/opt/it'"'"'s/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n"},
		{name: "quoted path with a space and a hash", entry: `mcp add agent-manager --type stdio --command '/opt/My #Tools/agent-manager' --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n"},
		{name: "semicolon after the value", entry: entry + ";\n"},
		{name: "another command after a semicolon", entry: entry + `; cache="$(printf ready)"` + "\n"},
		{name: "wrapped after a quoted path", entry: "mcp add agent-manager --type stdio --command '/opt/My #Tools/agent-manager' \\\n  --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"},
		{name: "quoted path naming a declaration", entry: `mcp add agent-manager --type stdio --command '/opt/a; mcp add agent-manager b/x' --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n"},
		{name: "value split across lines", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANA\` + "\n" + `GER_SESSION_ID}"` + "\n"},
		{name: "assignment before it", entry: "X=1 " + entry + "\n"},
		{name: "assignment with a quoted value before it", entry: "X='a b' Y=\"c\" " + entry + "\n"},
		{name: "continued after spaces", entry: "mcp add agent-manager \\\n  --type stdio --command /opt/agent-manager --args mcp \\\n  --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"},
		{name: "separated by tabs", entry: "mcp\tadd\tagent-manager\t--type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"},
		{name: "inline comment ending in a backslash before it", entry: "LABEL=ready # note \\\n" + entry + "\n"},
		{name: "escaped terminal backslash before it", entry: "cd /opt/x\\\\\n" + entry + "\n"},
		{name: "without forwarding", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "longer variable name", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID_OTHER "${AGENT_MANAGER_SESSION_ID}"` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "single-quoted value", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID '${AGENT_MANAGER_SESSION_ID}'` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "bare value", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID ${AGENT_MANAGER_SESSION_ID}` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "quoted flag and name", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp "--env" "AGENT_MANAGER_SESSION_ID" "${AGENT_MANAGER_SESSION_ID}"` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "extra argument after the value", entry: entry + " --timeout 5" + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "trailing comment", entry: entry + " # added by hand" + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "escaped space in the path", entry: `mcp add agent-manager --type stdio --command /opt/My\ #Tools/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "forwarding only after a separator", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp; agent-manager --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "forwarding inside a quoted args value", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args 'mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}" '` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "command through a substitution", entry: `mcp add agent-manager --type stdio --command "$(command -v agent-manager)" --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "forwarding inside a command substitution", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp $(printf x '--env' AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}" unused)` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		// Each is a declaration the manager must see, or it installs its block beside it.
		{name: "separated by tabs without forwarding", entry: "mcp\tadd\tagent-manager\t--type stdio --command /opt/agent-manager --args mcp\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "second declaration after a separator", entry: entry + "; mcp add agent-manager --type stdio --command /opt/x --args mcp" + "\n", refused: "multiple"},
		{name: "registration hidden behind an inline comment", entry: "LABEL=ready # note \\\n" + "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp" + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "registration hidden behind an escaped backslash", entry: "cd /opt/x\\\\\n" + "mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp" + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		// Inside single quotes a backslash-newline stays, so a flag split there is no flag.
		// A line with a substitution in it is read as it lies: a declaration
		// it mentions after a separator is counted, and it joins nothing.
		{name: "comment after a substitution", entry: "X=\"$(printf ready)\" # ; mcp add agent-manager --args mcp\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "registration continued from a substitution line", entry: "X=\"$(foo)\" \\\nmcp add agent-manager --type stdio --command /opt/agent-manager --args mcp\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "assignment before one without forwarding", entry: "X=1 mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp" + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "flag glued by a continuation", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp\` + "\n" + `--env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "backslash-newline inside single quotes", entry: `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp '--e\` + "\n" + `nv' AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"` + "\n", refused: "AGENT_MANAGER_SESSION_ID"},
		{name: "an assignment with nested quotes before it", entry: "LABEL=\"$(printf '\"')\"\n" + entry + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refused := applyCrushEntry(t, tc.entry)
			if !strings.Contains(refused, tc.refused) {
				t.Fatalf("err = %q, want it to say %q", refused, tc.refused)
			}
			if tc.refused == "" && refused != "" {
				t.Fatalf("a registration in the managed form was refused: %s", refused)
			}
		})
	}
}

// applyCrushrc writes content as a directory's crushrc, applies the Crush
// registration, and answers the file afterwards.
func applyCrushrc(t *testing.T, content string) (string, error) {
	t.Helper()
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	testenv.Must(t, os.WriteFile(path, []byte(content), 0o600))
	if _, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir()); err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), nil
}

// Text that mentions the declaration without being one declares nothing, so
// the managed block is installed beside it, unchanged itself: a comment, a
// declaration after a comment on the same line, and a line a continued
// command takes as its arguments.
func TestApplyCrushSeesNoDeclarationInComments(t *testing.T) {
	entry := `mcp add agent-manager --type stdio --command /opt/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}"`
	for _, tc := range []struct{ name, content string }{
		{"comment line", "# example; mcp add agent-manager --args mcp\n"},
		{"comment after a separator", "FOO=1 ; # note; mcp add agent-manager --args mcp\n"},
		{"arguments of a continued echo", "echo \"example\" \\\n" + entry + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, err := applyCrushrc(t, tc.content)
			if err != nil {
				t.Fatalf("a declaration inside a comment or a command's arguments was refused: %v", err)
			}
			if !strings.HasPrefix(after, tc.content) || !strings.Contains(after, "# Begin agent-manager MCP registration") {
				t.Fatalf("managed block was not installed beside the text: %q", after)
			}
		})
	}
}
