package mcpreg

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/YoanWai/agent-manager/internal/crushrc"
	"github.com/YoanWai/agent-manager/internal/hooks"
)

var crushMCPBlock = crushrc.Block{Name: "agent-manager MCP registration"}

var crushManualRegistration = regexp.MustCompile(`(?m)^\s*mcp\s+add\s+(?:agent-manager|'agent-manager'|"agent-manager")(?:\s|$)`)
var crushSessionForwarding = regexp.MustCompile(`--env\s+AGENT_MANAGER_SESSION_ID\s+(?:"\$\{AGENT_MANAGER_SESSION_ID\}"|\$\{AGENT_MANAGER_SESSION_ID\}|"\$AGENT_MANAGER_SESSION_ID"|\$AGENT_MANAGER_SESSION_ID)(?:\s|;|$)`)

// Crush reads MCP declarations from Bash configuration. The managed block
// expands the session id at launch rather than persisting the first row's id.
func ensureCrushRegistered(ctx context.Context, exe string, env map[string]string, cwd string) error {
	return crushrc.Update(ctx, env, cwd, func(data []byte) ([]byte, error) {
		updated, err := crushrcWithServer(data, exe)
		if err != nil {
			return nil, err
		}
		return updated, validateCrushManualEntries(data)
	})
}

func validateCrushManualEntries(data []byte) error {
	entries := crushManualEntries(data)
	if len(entries) > 1 {
		return errors.New("multiple agent-manager MCP entries found; keep only one")
	}
	start, _, err := crushMCPBlock.Range(string(data))
	managed := err == nil && start >= 0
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
		if crushMCPBlock.IsBegin(line) {
			managed = true
			continue
		}
		if crushMCPBlock.IsEnd(line) {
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

func crushrcWithServer(data []byte, exe string) ([]byte, error) {
	text := string(data)
	start, stop, err := crushMCPBlock.Range(text)
	if err != nil {
		return nil, err
	}
	block := crushMCPBlock.Begin() + "\n" + crushMCPEntry(exe) + "\n" + crushMCPBlock.End()
	if start >= 0 {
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
	return "mcp add agent-manager --type stdio --command " + crushrc.ShellQuote(exe) +
		" --args mcp --env " + hooks.EnvSessionID + " \"${" + hooks.EnvSessionID + "}\""
}
