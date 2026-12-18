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
		if !crushForwardsSession(entry) {
			return errors.New("the agent-manager MCP entry must forward AGENT_MANAGER_SESSION_ID; replace it with the managed block")
		}
		if managed {
			return errors.New("a manual agent-manager MCP entry coexists with the managed block; remove one declaration")
		}
	}
	return nil
}

// crushWithoutComment cuts an unquoted comment off a line. It reads quotes
// the way crushWords does, so the two never part a line differently.
func crushWithoutComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			if quote != '\'' {
				i++
			}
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

// crushForwardsSession says whether an entry hands the server its session id
// as an argument of its own. Words inside a quoted value, such as an --args
// string, reach the server as data. The flag and the name are literals, so
// their quotes come off; the value is read as written, since quotes decide
// whether its reference expands.
func crushForwardsSession(entry string) bool {
	words := crushWords(crushWithoutComment(entry))
	for i := 0; i+2 < len(words); i++ {
		if crushLiteral(words[i]) == "--env" && crushLiteral(words[i+1]) == hooks.EnvSessionID && crushSessionValue.MatchString(words[i+2]) {
			return true
		}
	}
	return false
}

// crushWords splits a line into the words Bash hands its command, up to the
// first command separator. Whitespace outside quotes ends a word, and each
// word keeps the quotes it was written with. Inside single quotes every
// byte is itself, a backslash included.
func crushWords(line string) []string {
	var words []string
	var word strings.Builder
	var quote byte
	flush := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'':
			word.WriteByte(c)
			if c == '\'' {
				quote = 0
			}
		case c == '\\' && i+1 < len(line):
			word.WriteString(line[i : i+2])
			i++
		case quote != 0:
			word.WriteByte(c)
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
			word.WriteByte(c)
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			flush()
		case c == ';' || c == '|' || c == '&':
			flush()
			return words
		default:
			word.WriteByte(c)
		}
	}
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

// crushLogicalLines joins the lines Bash continues with a backslash. Bash
// removes that backslash and its newline outright, inside a word too, and
// the next line's leading whitespace still separates words.
func crushLogicalLines(data []byte) []string {
	var lines []string
	continuing := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if continuing {
			lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\\") + strings.TrimRight(line, " \t\r")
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
