//go:build !windows

package mcpreg

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

// Crush evaluates its configuration under a set -u the user wrote, stops
// at the first unset variable, and then fails to start. Started by hand,
// no launch has exported the session id, so the block must still read to
// its end.
func TestApplyCrushWritesABlockThatSurvivesStrictMode(t *testing.T) {
	config := t.TempDir()
	_, err := Apply("crush", "/opt/agent-manager", t.TempDir(), "crush", map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir())
	testenv.Must(t, err)
	script := `set -u
mcp() { :; }
. "$1"
echo reached the end`
	cmd := exec.Command("sh", "-c", script, "sh", filepath.Join(config, "crushrc"))
	// The suite may run inside a launch, which has the id exported.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, hooks.EnvSessionID+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "reached the end") {
		t.Fatalf("the block stops a strict crushrc before its end: %v\n%s", err, out)
	}
}
