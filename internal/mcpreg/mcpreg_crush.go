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
var crushSessionValue = regexp.MustCompile(`^(?:"\$\{AGENT_MANAGER_SESSION_ID\}"|\$\{AGENT_MANAGER_SESSION_ID\}|"\$AGENT_MANAGER_SESSION_ID"|\$AGENT_MANAGER_SESSION_ID)$`)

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
		if crushRead(entry, 0).substitutes {
			return errors.New("the agent-manager MCP entry runs a command substitution, so whether it forwards AGENT_MANAGER_SESSION_ID cannot be read; replace it with the managed block")
		}
		if !crushForwardsSession(entry) {
			return errors.New("the agent-manager MCP entry must forward AGENT_MANAGER_SESSION_ID; replace it with the managed block")
		}
		if managed {
			return errors.New("a manual agent-manager MCP entry coexists with the managed block; remove one declaration")
		}
	}
	return nil
}

// crushReading is how a line of crushrc stands once it has been read the
// way Bash reads it.
type crushReading struct {
	// quote is the quote the line ends inside, 0 for none.
	quote byte
	// comment is where an unquoted comment starts, -1 for none.
	comment int
	// continuation is the backslash that joins the line to the next, -1 for none.
	continuation int
	// substitutes says whether the line runs a command substitution.
	substitutes bool
}

// crushRead reads line as Bash does, starting inside quote. Nothing past an
// unquoted comment is read.
func crushRead(line string, quote byte) crushReading {
	reading := crushReading{comment: -1, continuation: -1}
	last, lastQuote, escapedLast := -1, byte(0), false
	reading.quote = crushWalk(line, quote, func(i int, c byte, escaped bool, quoted byte) bool {
		switch {
		case crushStartsComment(line, i, c, escaped, quoted):
			reading.comment = i
			return false
		case !escaped && (c == '`' || c == '$' && i+1 < len(line) && line[i+1] == '('):
			reading.substitutes = reading.substitutes || quoted != '\''
		}
		last, lastQuote, escapedLast = i, quoted, escaped
		return true
	})
	if last >= 0 && !escapedLast && lastQuote != '\'' && line[last] == '\\' {
		reading.continuation = last
	}
	return reading
}

// crushStartsComment says whether the byte at line[i] opens a comment: an
// unescaped # outside quotes that no escaped whitespace precedes.
func crushStartsComment(line string, i int, c byte, escaped bool, quoted byte) bool {
	if c != '#' || escaped || quoted != 0 {
		return false
	}
	if i == 0 {
		return true
	}
	if line[i-1] != ' ' && line[i-1] != '\t' {
		return false
	}
	slashes := 0
	for j := i - 2; j >= 0 && line[j] == '\\'; j-- {
		slashes++
	}
	return slashes%2 == 0
}

// crushWalk hands visit each byte of line that Bash reads as part of the
// command, starting inside quote: the byte, whether a backslash escaped it,
// and the quote the line is in after it, 0 for none. Inside single quotes
// every byte is itself; outside them a backslash escapes the next. It stops
// at a byte visit refuses and answers the quote it stopped inside.
func crushWalk(line string, quote byte, visit func(i int, c byte, escaped bool, quoted byte) bool) byte {
	for i := 0; i < len(line); i++ {
		c, escaped := line[i], false
		switch {
		case c == '\\' && i+1 < len(line) && quote != '\'':
			i++
			c, escaped = line[i], true
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		}
		if !visit(i, c, escaped, quote) {
			break
		}
	}
	return quote
}

// crushForwardsSession says whether an entry hands the server its session id
// as an argument of its own. Words inside a quoted value, such as an --args
// string, reach the server as data. The flag and the name are literals, so
// their quotes come off; the value is read as written, since quotes decide
// whether its reference expands.
func crushForwardsSession(entry string) bool {
	words := crushWords(entry)
	for i := 0; i+2 < len(words); i++ {
		if crushLiteral(words[i]) == "--env" && crushLiteral(words[i+1]) == hooks.EnvSessionID && crushSessionValue.MatchString(words[i+2]) {
			return true
		}
	}
	return false
}

// crushWords splits a line into the words Bash hands its command, up to the
// first comment or command separator. Whitespace outside quotes ends a word,
// and each word keeps the quotes it was written with.
func crushWords(line string) []string {
	var words []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	crushWalk(line, 0, func(i int, c byte, escaped bool, quoted byte) bool {
		switch {
		case crushStartsComment(line, i, c, escaped, quoted):
			return false
		case escaped:
			word.WriteString(line[i-1 : i+1])
		case quoted != 0 || c == '\'' || c == '"':
			word.WriteByte(c)
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			flush()
		case c == ';' || c == '|' || c == '&':
			flush()
			return false
		default:
			word.WriteByte(c)
		}
		return true
	})
	flush()
	return words
}

// crushLiteral is the argument a word becomes once Bash takes off its quotes
// and escapes. It expands nothing, so it answers for a word only when the
// result holds no reference.
func crushLiteral(word string) string {
	var literal strings.Builder
	var quote byte
	for i := 0; i < len(word); i++ {
		c := word[i]
		switch {
		case quote == '\'':
			if c != '\'' {
				literal.WriteByte(c)
			} else {
				quote = 0
			}
		case quote != 0:
			switch {
			case c == '"':
				quote = 0
			case c == '\\' && i+1 < len(word) && strings.IndexByte("$`\"\\", word[i+1]) >= 0:
				i++
				literal.WriteByte(word[i])
			default:
				literal.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '\\' && i+1 < len(word):
			i++
			literal.WriteByte(word[i])
		default:
			literal.WriteByte(c)
		}
	}
	return literal.String()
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

// crushLogicalLines joins the lines Bash continues with a backslash, which
// it removes with its newline outright, inside a word too, while the next
// line's leading whitespace still separates words. Inside single quotes a
// backslash-newline stays, so there the line ends.
func crushLogicalLines(data []byte) []string {
	var lines []string
	var quote byte
	continuing := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		reading := crushRead(line, quote)
		if continuing {
			lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\\") + strings.TrimRight(line, " \t")
		} else {
			lines = append(lines, strings.TrimSpace(line))
		}
		quote, continuing = reading.quote, reading.continuation >= 0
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
