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

// A manual registration is read by the start of its line, and accepted
// only in the form the manager writes it. Bash reads a line by rules a
// reader of this size cannot carry, and each attempt to read a little more
// of them took an entry that forwards nothing for one that does, or
// refused one that forwards. What the guard does not read is Crush's to
// settle: a later declaration wins, and the managed block is the file's
// last, so only a declaration written below it, or in a crushrc of the
// project's own, replaces it. A registration refused costs the line it was
// written on.
var (
	// crushManualDeclaration finds a line that begins a declaration of the
	// server, so that one written in another form is refused rather than
	// left to replace the managed block.
	crushManualDeclaration = regexp.MustCompile(`^mcp[\t ]+add[\t ]+(?:agent-manager|'agent-manager'|"agent-manager")(?:$|[\s;|&])`)
	// crushForwardedRegistration is the entry the manager writes, up to the
	// session id it forwards. The path is plain, or quoted the way the
	// manager quotes it.
	crushForwardedRegistration = regexp.MustCompile(`^mcp[\t ]+add[\t ]+(?:agent-manager|'agent-manager'|"agent-manager")[\t ]+--type[\t ]+stdio[\t ]+--command[\t ]+([\w@%+=:,./~-]+|'[^']*(?:'"'"'[^']*)*')[\t ]+--args[\t ]+mcp[\t ]+--env[\t ]+AGENT_MANAGER_SESSION_ID[\t ]+"\$\{AGENT_MANAGER_SESSION_ID\}"`)
)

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
	if err != nil {
		return err
	}
	for _, entry := range entries {
		forwards, declaredAgain := crushForwardsSession(entry)
		if !forwards {
			return errors.New("the agent-manager MCP entry must forward AGENT_MANAGER_SESSION_ID as the managed block does; replace it with the managed block")
		}
		if declaredAgain {
			return errors.New("multiple agent-manager MCP entries found; keep only one")
		}
		if start >= 0 {
			return errors.New("a manual agent-manager MCP entry coexists with the managed block; remove one declaration")
		}
	}
	return nil
}

// crushForwardsSession says whether an entry is the registration the
// manager writes, and whether another declaration of the server follows
// it after a command separator, which is a second entry.
func crushForwardsSession(entry string) (forwards, declaredAgain bool) {
	forwarded := crushForwardedRegistration.FindStringIndex(entry)
	if forwarded == nil {
		return false, false
	}
	rest := strings.TrimLeft(entry[forwarded[1]:], " \t")
	if rest != "" && !strings.ContainsRune(";|&", rune(rest[0])) {
		return false, false
	}
	return true, rest != "" && crushManualDeclaration.MatchString(strings.TrimLeft(rest[1:], " \t"))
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
		if !managed && crushManualDeclaration.MatchString(line) {
			entries = append(entries, line)
		}
	}
	return entries
}

// crushLogicalLines joins the lines a trailing backslash continues, as Bash
// removes that backslash and its newline. Only the line's last byte
// continues it: one a space follows escapes that space instead. The next
// line keeps its leading whitespace, which still separates words. A comment
// continues nothing, and a marker line is never folded into another.
func crushLogicalLines(data []byte) []string {
	var lines []string
	continuing := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		marker := crushMCPBlock.IsBegin(line) || crushMCPBlock.IsEnd(line)
		if continuing && !marker {
			lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\\") + strings.TrimRight(line, " \t")
		} else {
			lines = append(lines, strings.TrimSpace(line))
		}
		continuing = !strings.HasPrefix(strings.TrimSpace(line), "#") && strings.HasSuffix(line, "\\")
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
