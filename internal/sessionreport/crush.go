package sessionreport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
)

const crushReportBegin = "# Begin agent-manager conversation reporting"
const crushReportEnd = "# End agent-manager conversation reporting"

var crushReportingTimeout = 2 * time.Minute

// ensureCrushReporting keeps both lifecycle hooks in Crush's global Bash
// configuration. SessionStart names a new conversation; TurnStart names the
// conversation after an interactive resume or picker switch.
func ensureCrushReporting(ctx context.Context, target Target, env map[string]string) error {
	path, err := crushConfigPath(env, target.Cwd)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("crush configuration %s: %w", path, err)
		}
		path = resolved
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	unlock, err := atomicfile.Lock(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	perm := os.FileMode(0o600)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		data = nil
	case err != nil:
		return err
	default:
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		perm = info.Mode().Perm()
	}
	command := HookCommand(target.Exe, "crush", "session_id") + " " + spawnedFlag
	updated, err := crushrcWithReporting(data, target.Exe, command)
	if err != nil {
		return fmt.Errorf("crush configuration %s: %w", path, err)
	}
	return atomicfile.WriteIfChanged(path, updated, perm)
}

var crushManualMCP = regexp.MustCompile(`(?m)^\s*mcp\s+add\s+agent-manager(?:\s|$)`)

func crushrcWithReporting(data []byte, exe, command string) ([]byte, error) {
	text := string(data)
	begin, end := strings.Count(text, crushReportBegin), strings.Count(text, crushReportEnd)
	if begin != end || begin > 1 {
		return nil, errors.New("unpaired agent-manager conversation reporting markers")
	}
	var block string
	if !crushManualMCP.MatchString(text) {
		block = "# Begin agent-manager MCP registration\n" +
			"mcp add agent-manager --type stdio --command " + crushQuote(exe) + " --args mcp --env AGENT_MANAGER_SESSION_ID \"${AGENT_MANAGER_SESSION_ID}\"\n" +
			"# End agent-manager MCP registration\n"
	}
	block += crushReportBegin + "\n" +
		"hook add SessionStart --name agent-manager --command " + crushQuote(command+" --state idle --state-event start") + "\n" +
		"hook add SessionEnd --name agent-manager --command " + crushQuote("rm -f \"$AGENT_MANAGER_STATUS_FILE\"") + "\n" +
		"hook add TurnStart --name agent-manager --command " + crushQuote(command+" --state working --state-event start") + "\n" +
		"hook add TurnEnd --name agent-manager --command " + crushQuote(command+" --state finished --state-event end") + "\n" +
		"hook add StopFailure --name agent-manager --command " + crushQuote(command+" --state errored --state-event end") + "\n" +
		"hook add Interrupt --name agent-manager --command " + crushQuote(command+" --state idle --state-event end") + "\n" +
		crushReportEnd
	if begin == 1 {
		start := strings.Index(text, crushReportBegin)
		stop := strings.Index(text, crushReportEnd)
		if start > stop {
			return nil, errors.New("reversed agent-manager conversation reporting markers")
		}
		return []byte(text[:start] + block + text[stop+len(crushReportEnd):]), nil
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return []byte(text + block + "\n"), nil
}

// crushrc is Bash on every platform where conversation reporting runs.
func crushQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func crushConfigPath(env map[string]string, cwd string) (string, error) {
	resolve := func(dir string) string {
		if !filepath.IsAbs(dir) {
			return filepath.Join(cwd, dir)
		}
		return dir
	}
	if dir := crushEnvironment(env, "CRUSH_GLOBAL_CONFIG"); dir != "" {
		return filepath.Join(resolve(dir), "crushrc"), nil
	}
	if dir := crushEnvironment(env, "XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(resolve(dir), "crush", "crushrc"), nil
	}
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	home := crushEnvironment(env, homeVariable)
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(resolve(home), ".config", "crush", "crushrc"), nil
}

func crushEnvironment(env map[string]string, key string) string {
	for name, value := range env {
		if name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key) {
			return value
		}
	}
	return os.Getenv(key)
}
