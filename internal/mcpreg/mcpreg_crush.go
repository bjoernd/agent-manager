package mcpreg

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/hooks"
)

const crushMCPBegin = "# Begin agent-manager MCP registration"
const crushMCPEnd = "# End agent-manager MCP registration"

var crushManualRegistration = regexp.MustCompile(`(?m)^\s*mcp\s+add\s+agent-manager(?:\s|$)`)

func crushConfigPath(env map[string]string) (string, error) {
	if dir := crushEnvironment(env, "CRUSH_GLOBAL_CONFIG"); dir != "" {
		return filepath.Join(dir, "crushrc"), nil
	}
	if dir := crushEnvironment(env, "XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "crush", "crushrc"), nil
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
	return filepath.Join(home, ".config", "crush", "crushrc"), nil
}

func crushEnvironment(env map[string]string, key string) string {
	for name, value := range env {
		if name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key) {
			return value
		}
	}
	return os.Getenv(key)
}

// Crush reads MCP declarations from Bash configuration. The managed block
// expands the session id at launch rather than persisting the first row's id.
func ensureCrushRegistered(exe string, env map[string]string) error {
	path, err := crushConfigPath(env)
	if err != nil {
		return err
	}
	// Atomic replacement must update a dotfiles symlink's target, not the link.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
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
	updated, err := crushrcWithServer(data, exe)
	if err != nil {
		return fmt.Errorf("crush configuration %s: %w", path, err)
	}
	return atomicfile.WriteIfChanged(path, updated, perm)
}

func crushrcWithServer(data []byte, exe string) ([]byte, error) {
	text := string(data)
	begin, end := strings.Count(text, crushMCPBegin), strings.Count(text, crushMCPEnd)
	if begin != end || begin > 1 {
		return nil, errors.New("unpaired agent-manager MCP registration markers")
	}
	block := crushMCPBegin + "\n" + crushMCPEntry(exe) + "\n" + crushMCPEnd
	if begin == 1 {
		start := strings.Index(text, crushMCPBegin)
		stop := strings.Index(text, crushMCPEnd)
		if start > stop {
			return nil, errors.New("reversed agent-manager MCP registration markers")
		}
		return []byte(text[:start] + block + text[stop+len(crushMCPEnd):]), nil
	}
	if crushManualRegistration.MatchString(text) {
		return data, nil
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return []byte(text + block + "\n"), nil
}

func crushMCPEntry(exe string) string {
	return "mcp add agent-manager --type stdio --command " + crushShellQuote(exe) +
		" --args mcp --env " + hooks.EnvSessionID + " \"${" + hooks.EnvSessionID + "}\""
}

// crushrc is Bash on every platform, including where the pane shell is not.
func crushShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
