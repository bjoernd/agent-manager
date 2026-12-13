package mcpreg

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

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/hooks"
)

const crushMCPBegin = "# Begin agent-manager MCP registration"
const crushMCPEnd = "# End agent-manager MCP registration"

var crushManualRegistration = regexp.MustCompile(`(?m)^\s*mcp\s+add\s+agent-manager(?:\s|$)`)
var crushSessionForwarding = regexp.MustCompile(`--env\s+AGENT_MANAGER_SESSION_ID\s+(?:"\$\{AGENT_MANAGER_SESSION_ID\}"|\$\{AGENT_MANAGER_SESSION_ID\}|"\$AGENT_MANAGER_SESSION_ID"|\$AGENT_MANAGER_SESSION_ID)(?:\s|;|$)`)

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

// Crush reads MCP declarations from Bash configuration. The managed block
// expands the session id at launch rather than persisting the first row's id.
func ensureCrushRegistered(ctx context.Context, exe string, env map[string]string, cwd string) error {
	path, err := crushConfigPath(env, cwd)
	if err != nil {
		return err
	}
	// Atomic replacement must update a dotfiles symlink's target, not the link.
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
	updated, err := crushrcWithServer(data, exe)
	if err != nil {
		return fmt.Errorf("crush configuration %s: %w", path, err)
	}
	if err := validateCrushManualEntries(data); err != nil {
		return fmt.Errorf("crush configuration %s: %w", path, err)
	}
	return atomicfile.WriteIfChanged(path, updated, perm)
}

func validateCrushManualEntries(data []byte) error {
	entries := crushManualEntries(data)
	if len(entries) > 1 {
		return errors.New("multiple agent-manager MCP entries found; keep only one")
	}
	managed := crushMarkerCount(data, crushMCPBegin) == 1
	for _, entry := range entries {
		if !crushSessionForwarding.MatchString(crushWithoutComment(entry)) {
			return errors.New("the agent-manager MCP entry must forward AGENT_MANAGER_SESSION_ID; replace it with the managed block")
		}
		if managed {
			return errors.New("a manual agent-manager MCP entry coexists with the managed block; remove one declaration")
		}
	}
	return nil
}

func crushWithoutComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '\'', '"':
			switch quote {
			case 0:
				quote = line[i]
			case line[i]:
				quote = 0
			}
		case '#':
			boundary := i == 0 || line[i-1] == ' ' || line[i-1] == '\t'
			if boundary && i > 0 {
				slashes := 0
				for j := i - 2; j >= 0 && line[j] == '\\'; j-- {
					slashes++
				}
				boundary = slashes%2 == 0
			}
			if quote == 0 && boundary {
				return line[:i]
			}
		}
	}
	return line
}

func crushManualEntries(data []byte) []string {
	var entries []string
	managed := false
	for _, line := range crushLogicalLines(data) {
		if crushMarkerEqual(line, crushMCPBegin) {
			managed = true
			continue
		}
		if crushMarkerEqual(line, crushMCPEnd) {
			managed = false
			continue
		}
		if !managed && crushManualRegistration.MatchString(line) {
			entries = append(entries, line)
		}
	}
	return entries
}

func crushLogicalLines(data []byte) []string {
	var lines []string
	continuing := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if continuing {
			lines[len(lines)-1] += " " + trimmed
		} else {
			lines = append(lines, trimmed)
		}
		continuing = !strings.HasPrefix(trimmed, "#") && strings.HasSuffix(trimmed, "\\")
	}
	return lines
}

func crushMarkerEqual(line, marker string) bool {
	return strings.TrimSpace(line) == marker
}

func crushMarkerCount(data []byte, marker string) int {
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if crushMarkerEqual(line, marker) {
			count++
		}
	}
	return count
}

func crushMarkerRange(text, beginMarker, endMarker string) (int, int) {
	start, stop := 0, 0
	offset := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		lineEnd := offset + len(line)
		if strings.HasSuffix(line, "\n") {
			lineEnd--
		}
		switch {
		case crushMarkerEqual(line, beginMarker):
			start = offset
		case crushMarkerEqual(line, endMarker):
			stop = lineEnd
		}
		offset += len(line)
	}
	return start, stop
}

func crushrcWithServer(data []byte, exe string) ([]byte, error) {
	text := string(data)
	begin, end := crushMarkerCount(data, crushMCPBegin), crushMarkerCount(data, crushMCPEnd)
	if begin != end || begin > 1 {
		return nil, errors.New("unpaired agent-manager MCP registration markers")
	}
	block := crushMCPBegin + "\n" + crushMCPEntry(exe) + "\n" + crushMCPEnd
	if begin == 1 {
		start, stop := crushMarkerRange(text, crushMCPBegin, crushMCPEnd)
		if start > stop {
			return nil, errors.New("reversed agent-manager MCP registration markers")
		}
		return []byte(text[:start] + block + text[stop:]), nil
	}
	if len(crushManualEntries(data)) > 0 {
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
