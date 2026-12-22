// Package crushrc edits Crush's global configuration, a Bash file on every
// platform. The manager keeps what it adds in marked blocks and leaves the
// rest of the file to the user.
package crushrc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
)

// Path is where Crush's global configuration lives for a launch with env in
// cwd. Crush reads CRUSH_GLOBAL_CONFIG before XDG_CONFIG_HOME and the home
// directory, and a relative directory is the session's.
func Path(env map[string]string, cwd string) (string, error) {
	dir, err := directory(env)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dir)
	}
	return filepath.Join(dir, "crushrc"), nil
}

// UnderDirectory says whether Crush reads its configuration from under the
// launch's own directory, which every relative root makes the session's.
func UnderDirectory(env map[string]string) bool {
	dir, err := directory(env)
	return err == nil && !filepath.IsAbs(dir)
}

// directory is the directory Crush reads its crushrc from, relative when
// the root in env is.
func directory(env map[string]string) (string, error) {
	if dir := environment(env, "CRUSH_GLOBAL_CONFIG"); dir != "" {
		return dir, nil
	}
	if dir := environment(env, "XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "crush"), nil
	}
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	home := environment(env, homeVariable)
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(home, ".config", "crush"), nil
}

func environment(env map[string]string, key string) string {
	for name, value := range env {
		if name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key) {
			return value
		}
	}
	return os.Getenv(key)
}

// A Block is a span of crushrc the manager owns, between a begin and an end
// marker line that name it.
type Block struct{ Name string }

// Begin is the line that opens the block.
func (b Block) Begin() string { return "# Begin " + b.Name }

// End is the line that closes it.
func (b Block) End() string { return "# End " + b.Name }

// IsBegin says whether line is the block's begin marker.
func (b Block) IsBegin(line string) bool { return strings.TrimSpace(line) == b.Begin() }

// IsEnd says whether line is the block's end marker.
func (b Block) IsEnd(line string) bool { return strings.TrimSpace(line) == b.End() }

// Range is where the block lies in text, from the start of its begin marker
// line to the end of its end marker line, or -1 when text has none. A marker
// is a line of its own: its wording quoted in a comment is the user's text.
func (b Block) Range(text string) (start, stop int, err error) {
	unpaired := errors.New("unpaired " + b.Name + " markers")
	start, stop = -1, -1
	offset := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		switch {
		case b.IsBegin(line):
			if start >= 0 {
				return 0, 0, unpaired
			}
			start = offset
		case b.IsEnd(line):
			if stop >= 0 {
				return 0, 0, unpaired
			}
			stop = offset + len(strings.TrimSuffix(line, "\n"))
		}
		offset += len(line)
	}
	if (start < 0) != (stop < 0) {
		return 0, 0, unpaired
	}
	if start > stop {
		return 0, 0, errors.New("reversed " + b.Name + " markers")
	}
	return start, stop, nil
}

// Update rewrites Crush's global configuration for edit, under the lock every
// writer shares, and keeps the file's permissions. edit receives the file's
// content, nil when none exists, and returns the content to write.
func Update(ctx context.Context, env map[string]string, cwd string, edit func(data []byte) ([]byte, error)) error {
	path, err := Path(env, cwd)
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
	updated, err := edit(data)
	if err != nil {
		return fmt.Errorf("crush configuration %s: %w", path, err)
	}
	return atomicfile.WriteIfChanged(path, updated, perm)
}

// ShellQuote quotes value for crushrc, which is Bash on every platform,
// including where the pane shell is not.
func ShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
