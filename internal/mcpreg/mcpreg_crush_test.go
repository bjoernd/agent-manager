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

func TestApplyCrushLockWaitHonorsRegistrationTimeout(t *testing.T) {
	shortenRegistrationTimeout(t, 30*time.Millisecond)
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	unlock, err := atomicfile.Lock(context.Background(), path)
	testenv.Must(t, err)
	defer func() { testenv.Must(t, unlock()) }()

	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	if _, err := Apply("crush", "/opt/bin/agent-manager", t.TempDir(), "crush", env, t.TempDir()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Apply error = %v, want deadline exceeded", err)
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

func TestApplyCrushAcceptsEscapedWhitespaceBeforeAHash(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "mcp add agent-manager --type stdio --command /opt/My\\ #Tools/agent-manager --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n"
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
		t.Fatalf("escaped executable path changed: %q", data)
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

// A forwarded session id is two words of the command. Words inside a quoted
// value, such as an --args string, reach the server as data.
func TestApplyCrushRejectsForwardingInsideAQuotedValue(t *testing.T) {
	for _, entry := range []string{
		`mcp add agent-manager --type stdio --command /opt/agent-manager --args 'mcp --env AGENT_MANAGER_SESSION_ID "${AGENT_MANAGER_SESSION_ID}" '` + "\n",
		`mcp add agent-manager --type stdio --command "/opt/agent-manager --env AGENT_MANAGER_SESSION_ID ${AGENT_MANAGER_SESSION_ID}" --args mcp` + "\n",
	} {
		config := t.TempDir()
		path := filepath.Join(config, "crushrc")
		testenv.Must(t, os.WriteFile(path, []byte(entry), 0o600))
		_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "AGENT_MANAGER_SESSION_ID") {
			t.Fatalf("%q: err = %v, want the entry refused", entry, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != entry {
			t.Fatalf("configuration changed: %q", data)
		}
	}
}
