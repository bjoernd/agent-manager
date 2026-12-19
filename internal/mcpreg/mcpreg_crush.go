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

// A manual registration is read only in the form the manager writes it.
// Bash reads a line by rules a reader of this size cannot carry, and each
// attempt to read a little more of them took an entry that forwards nothing
// for one that does. A registration refused costs the line it was written
// on: the launch installs the managed block once that line is gone.
var (
	// crushManualDeclaration finds each declaration of the server in a line,
	// also one that follows a command separator, so that a second entry on
	// the same line is counted and one written in another form is refused
	// rather than left beside the managed block.
	crushManualDeclaration = regexp.MustCompile(`(?:^|[;|&])[\t ]*mcp[\t ]+add[\t ]+(?:agent-manager|'agent-manager'|"agent-manager")(?:$|[\s;|&])`)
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
		if !crushForwardsSession(entry) {
			return errors.New("the agent-manager MCP entry must forward AGENT_MANAGER_SESSION_ID as the managed block does; replace it with the managed block")
		}
		if start >= 0 {
			return errors.New("a manual agent-manager MCP entry coexists with the managed block; remove one declaration")
		}
	}
	return nil
}

// crushForwardsSession says whether an entry is the registration the
// manager writes, ended by the line or a command separator. What follows a
// separator is another command.
func crushForwardsSession(entry string) bool {
	forwarded := crushForwardedRegistration.FindStringIndex(entry)
	if forwarded == nil {
		return false
	}
	rest := strings.TrimLeft(entry[forwarded[1]:], " \t")
	return rest == "" || strings.ContainsRune(";|&", rune(rest[0]))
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
		if managed {
			continue
		}
		// An entry runs from its first word, so that the grammar reads it
		// whether the line starts with it or a separator does.
		for _, declaration := range crushManualDeclaration.FindAllStringIndex(line, -1) {
			entries = append(entries, line[declaration[0]+strings.Index(line[declaration[0]:], "mcp"):])
		}
	}
	return entries
}

// crushLogicalLines joins the lines a trailing backslash continues, as Bash
// removes that backslash and its newline. The next line keeps its leading
// whitespace, which still separates words. A line is joined only when
// nothing on it can change what its last backslash means: an odd run of
// backslashes, and no quote, comment or substitution character, since
// inside any of those the same backslash stays. A line left unjoined can
// only cost a refusal, while one wrongly joined hides the next line.
func crushLogicalLines(data []byte) []string {
	var lines []string
	continuing := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		if continuing {
			lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\\") + line
		} else {
			lines = append(lines, strings.TrimSpace(line))
		}
		continuing = crushContinues(lines[len(lines)-1])
	}
	return lines
}

func crushContinues(line string) bool {
	if strings.ContainsAny(line, "'\"`#$") {
		return false
	}
	return (len(line)-len(strings.TrimRight(line, "\\")))%2 == 1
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
