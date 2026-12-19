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
	// also one that follows a command separator or an assignment, so that
	// a second entry on the same line is counted and one written in another
	// form is refused rather than left beside the managed block. Its group
	// is the declaration from its first word.
	crushManualDeclaration = regexp.MustCompile(`(?:^|[;|&])[\t ]*(?:[A-Za-z_][A-Za-z0-9_]*=(?:'[^']*'|"[^"]*"|[^\s;|&'"]+)[\t ]+)*(mcp[\t ]+add[\t ]+(?:agent-manager|'agent-manager'|"agent-manager")(?:$|[\s;|&]))`)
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
		read := crushReadLine(line)
		if managed || strings.HasPrefix(line, "#") {
			continue
		}
		text := line
		if read.comment >= 0 {
			text = line[:read.comment]
		}
		// An entry runs from its first word, so that the grammar reads it
		// whether the line starts with it or a separator does.
		for _, declaration := range crushManualDeclaration.FindAllStringSubmatchIndex(text, -1) {
			// A separator opens a command only outside quotes.
			if read.known && strings.ContainsRune(";|&", rune(text[declaration[0]])) && read.inside[declaration[0]] != 0 {
				continue
			}
			entries = append(entries, line[declaration[2]:])
		}
	}
	return entries
}

// crushLogicalLines joins the lines a trailing backslash continues, as Bash
// removes that backslash and its newline. The next line keeps its leading
// whitespace, which still separates words. crushContinues says which
// backslashes those are; a line it leaves unjoined can only cost a refusal,
// while one wrongly joined hides the next line.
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

// crushContinues says whether the line ends in a backslash that joins it to
// the next line. Inside single quotes that backslash stays, and one inside
// a comment or escaped by another is not a line's last word.
func crushContinues(line string) bool {
	read := crushReadLine(line)
	if !read.known || read.comment >= 0 || !strings.HasSuffix(line, "\\") {
		return false
	}
	last := len(line) - 1
	return !read.escaped[last] && read.inside[last] != '\''
}

// crushLine is one line of crushrc as far as Bash can be read in it.
type crushLine struct {
	// inside is the quote each byte sits inside, 0 for none, and escaped
	// whether a backslash escaped the byte.
	inside  []byte
	escaped []bool
	// comment is where an unquoted comment starts, -1 for none.
	comment int
	// known is false for a line with a substitution or a parenthesis in it,
	// since either opens a quoting context of its own: such a line is read
	// as it lies.
	known bool
}

// crushReadLine walks a line the way Bash does. Inside single quotes every
// byte is itself; outside them a backslash escapes the next byte, and an
// expansion in braces is one word. A # that starts a word outside quotes
// begins a comment that runs to the line's end.
func crushReadLine(line string) crushLine {
	read := crushLine{comment: -1, known: !strings.ContainsAny(line, "(`") && !strings.Contains(line, "$'") && !strings.Contains(line, `$"`)}
	if !read.known {
		return read
	}
	read.inside, read.escaped = make([]byte, len(line)), make([]bool, len(line))
	var quote byte
	for i := 0; i < len(line); i++ {
		read.inside[i] = quote
		c := line[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\\' && i+1 < len(line):
			read.inside[i+1], read.escaped[i+1] = quote, true
			i++
		case c == '$' && i+1 < len(line) && line[i+1] == '{':
			for i+1 < len(line) && line[i+1] != '}' {
				i++
				read.inside[i] = quote
			}
		case quote == '"':
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && crushWordStarts(line, i, read.escaped):
			read.comment = i
			return read
		}
	}
	return read
}

// crushWordStarts says whether a # at line[i] begins a word: it is the
// line's first byte, or follows whitespace that no backslash escaped.
func crushWordStarts(line string, i int, escaped []bool) bool {
	if i == 0 {
		return true
	}
	return (line[i-1] == ' ' || line[i-1] == '\t') && !escaped[i-1]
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
