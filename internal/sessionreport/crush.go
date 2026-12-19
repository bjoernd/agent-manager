package sessionreport

import (
	"context"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/crushrc"
)

var crushReportBlock = crushrc.Block{Name: "agent-manager conversation reporting"}

// LockWait is how long a launch waits for Crush's configuration lock, which
// every writer of crushrc takes, before it starts the agent unwired.
var LockWait = 2 * time.Minute

// ensureCrushReporting keeps both lifecycle hooks in Crush's global Bash
// configuration. SessionStart names a new conversation; TurnStart names the
// conversation after an interactive resume or picker switch.
func ensureCrushReporting(ctx context.Context, target Target, env map[string]string) error {
	command := HookCommand(target.Exe, "crush", "session_id") + " " + spawnedFlag
	return crushrc.Update(ctx, env, target.Cwd, func(data []byte) ([]byte, error) {
		return crushrcWithReporting(data, command)
	})
}

func crushrcWithReporting(data []byte, command string) ([]byte, error) {
	text := string(data)
	start, stop, err := crushReportBlock.Range(text)
	if err != nil {
		return nil, err
	}
	block := crushReportBlock.Begin() + "\n" +
		"hook add SessionStart --name agent-manager --command " + crushrc.ShellQuote(command+" --state idle --state-event start") + "\n" +
		"hook add SessionEnd --name agent-manager --command " + crushrc.ShellQuote("rm -f \"${AGENT_MANAGER_STATUS_FILE}\"") + "\n" +
		"hook add TurnStart --name agent-manager --command " + crushrc.ShellQuote(command+" --state working --state-event start") + "\n" +
		"hook add TurnEnd --name agent-manager --command " + crushrc.ShellQuote(command+" --state finished --state-event end") + "\n" +
		"hook add StopFailure --name agent-manager --command " + crushrc.ShellQuote(command+" --state errored --state-event end") + "\n" +
		"hook add Interrupt --name agent-manager --command " + crushrc.ShellQuote(command+" --state idle --state-event end") + "\n" +
		crushReportBlock.End()
	if start >= 0 {
		return []byte(text[:start] + block + text[stop:]), nil
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return []byte(text + block + "\n"), nil
}
