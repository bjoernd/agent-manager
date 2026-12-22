package crushrc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestPathFollowsTheLaunchEnvironment(t *testing.T) {
	t.Setenv("CRUSH_GLOBAL_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	global, xdg := t.TempDir(), t.TempDir()
	path, err := Path(map[string]string{"CRUSH_GLOBAL_CONFIG": global, "XDG_CONFIG_HOME": xdg}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(global, "crushrc"); path != want {
		t.Fatalf("global path = %q want %q", path, want)
	}
	path, err = Path(map[string]string{"XDG_CONFIG_HOME": xdg}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(xdg, "crush", "crushrc"); path != want {
		t.Fatalf("XDG path = %q want %q", path, want)
	}
	home := t.TempDir()
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	path, err = Path(map[string]string{homeVariable: home}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".config", "crush", "crushrc"); path != want {
		t.Fatalf("home path = %q want %q", path, want)
	}
	cwd := t.TempDir()
	path, err = Path(map[string]string{homeVariable: "relative-home"}, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cwd, "relative-home", ".config", "crush", "crushrc"); path != want {
		t.Fatalf("relative home path = %q want %q", path, want)
	}
}

// A marker is a line of its own, wherever it sits; only whole lines delimit
// the block.
func TestBlockRange(t *testing.T) {
	block := Block{Name: "agent-manager test"}
	begin, end := block.Begin(), block.End()
	unpaired := "unpaired agent-manager test markers"
	for _, tc := range []struct {
		name        string
		text        string
		start, stop int
		err, after  string
	}{
		{name: "empty", text: "", start: -1, stop: -1},
		{name: "absent", text: "export A=1\n", start: -1, stop: -1},
		{name: "alone", text: begin + "\nold\n" + end + "\n", start: 0, stop: len(begin + "\nold\n" + end), after: "\n"},
		{name: "mid-file", text: "export A=1\n" + begin + "\nold\n" + end + "\nexport B=2\n", start: len("export A=1\n"), stop: len("export A=1\n" + begin + "\nold\n" + end), after: "\nexport B=2\n"},
		{name: "last line without a newline", text: begin + "\nold\n" + end, start: 0, stop: len(begin + "\nold\n" + end)},
		{name: "indented markers", text: "  " + begin + "\nold\n\t" + end + "\n", start: 0, stop: len("  " + begin + "\nold\n\t" + end), after: "\n"},
		{name: "carriage returns", text: begin + "\r\nold\r\n" + end + "\r\n", start: 0, stop: len(begin + "\r\nold\r\n" + end + "\r"), after: "\n"},
		{name: "quoted in comments", text: "# Example: " + begin + "\nexport A=1\n# Example: " + end + "\n", start: -1, stop: -1},
		{name: "lone begin", text: begin + "\n", err: unpaired},
		{name: "lone end", text: end + "\n", err: unpaired},
		{name: "quoted begin beside a real end", text: "# Example: " + begin + "\n" + end + "\n", err: unpaired},
		{name: "two begins", text: begin + "\n" + begin + "\n" + end + "\n", err: unpaired},
		{name: "two ends", text: begin + "\n" + end + "\n" + end + "\n", err: unpaired},
		{name: "reversed", text: end + "\n" + begin + "\n", err: "reversed agent-manager test markers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, stop, err := block.Range(tc.text)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || start != tc.start || stop != tc.stop {
				t.Fatalf("Range = (%d, %d, %v), want (%d, %d, nil)", start, stop, err, tc.start, tc.stop)
			}
			if start < 0 {
				return
			}
			if got := blockLines(tc.text[start:stop]); got != begin+"\nold\n"+end {
				t.Fatalf("range covers %q, want %q", tc.text[start:stop], begin+"\nold\n"+end)
			}
			if !strings.HasPrefix(tc.text[stop:], tc.after) {
				t.Fatalf("text after the range = %q, want it to start with %q", tc.text[stop:], tc.after)
			}
		})
	}
}

// blockLines is the range's lines without their indentation and line endings.
func blockLines(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		lines = append(lines, strings.TrimSpace(line))
	}
	return strings.Join(lines, "\n")
}

func TestUpdateHandsEditTheFileAndWritesItsAnswer(t *testing.T) {
	config := t.TempDir()
	env := map[string]string{"CRUSH_GLOBAL_CONFIG": config}
	path := filepath.Join(config, "crushrc")
	cwd := t.TempDir()
	testenv.Must(t, Update(context.Background(), env, cwd, func(data []byte) ([]byte, error) {
		if data != nil {
			return nil, errors.New("a missing file is no content")
		}
		return []byte("export A=1\n"), nil
	}))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "export A=1\n" {
		t.Fatalf("crushrc = %q", data)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("a new crushrc has mode %o, want 600", info.Mode().Perm())
		}
	}
	testenv.Must(t, os.Chmod(path, 0o640))
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	originalMode := originalInfo.Mode().Perm()
	testenv.Must(t, Update(context.Background(), env, cwd, func(data []byte) ([]byte, error) {
		return append(data, "export B=2\n"...), nil
	}))
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "export A=1\nexport B=2\n" {
		t.Fatalf("crushrc = %q", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != originalMode {
		t.Fatalf("an edited crushrc has mode %o, want %o", info.Mode().Perm(), originalMode)
	}
}

func TestUpdateLeavesTheFileWhenEditRefuses(t *testing.T) {
	config := t.TempDir()
	path := filepath.Join(config, "crushrc")
	original := "export KEEP=yes\n"
	testenv.Must(t, os.WriteFile(path, []byte(original), 0o640))
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	originalMode := originalInfo.Mode().Perm()
	err = Update(context.Background(), map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir(), func([]byte) ([]byte, error) {
		return nil, errors.New("broken block")
	})
	if err == nil || !strings.Contains(err.Error(), "crush configuration "+path) || !strings.Contains(err.Error(), "broken block") {
		t.Fatalf("err = %v, want the configuration path and the edit's reason", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("a refused edit changed crushrc: %q", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != originalMode {
		t.Fatalf("a refused edit changed the mode to %o, want %o", info.Mode().Perm(), originalMode)
	}
}

// A link to a missing file is the user's to repair: nothing is created,
// written through the link, or put in its place.
func TestUpdateRefusesADanglingLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	config := t.TempDir()
	target := filepath.Join(t.TempDir(), "missing-crushrc")
	path := filepath.Join(config, "crushrc")
	testenv.Must(t, os.Symlink(target, path))
	edited := false
	err := Update(context.Background(), map[string]string{"CRUSH_GLOBAL_CONFIG": config}, t.TempDir(), func(data []byte) ([]byte, error) {
		edited = true
		return append(data, "export A=1\n"...), nil
	})
	if err == nil || !strings.Contains(err.Error(), "crush configuration "+path) {
		t.Fatalf("err = %v, want the link's path", err)
	}
	if edited {
		t.Fatal("a dangling link was read")
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("crushrc symlink was replaced")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("dangling target was created: %v", err)
	}
}

func TestShellQuoteQuotesForBash(t *testing.T) {
	if got := ShellQuote(`/opt/it's/agent-manager`); got != `'/opt/it'"'"'s/agent-manager'` {
		t.Fatalf("ShellQuote = %q", got)
	}
}

// The configuration lies under the launch's directory exactly when Crush
// reads it from a relative root, the first of its three that is set.
func TestUnderDirectoryFollowsTheRootCrushReads(t *testing.T) {
	t.Setenv("CRUSH_GLOBAL_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	global, xdg := filepath.Join(t.TempDir(), "crush"), filepath.Join(t.TempDir(), ".config")
	for name, tc := range map[string]struct {
		env  map[string]string
		want bool
	}{
		"no root set":                       {map[string]string{}, false},
		"an absolute global config":         {map[string]string{"CRUSH_GLOBAL_CONFIG": global}, false},
		"a relative global config":          {map[string]string{"CRUSH_GLOBAL_CONFIG": ".crush"}, true},
		"an absolute config home":           {map[string]string{"XDG_CONFIG_HOME": xdg}, false},
		"a relative config home":            {map[string]string{"XDG_CONFIG_HOME": "config"}, true},
		"the global config before the home": {map[string]string{"CRUSH_GLOBAL_CONFIG": global, "XDG_CONFIG_HOME": "config"}, false},
		"a relative home directory":         {map[string]string{homeVariable: "home"}, true},
	} {
		if got := UnderDirectory(tc.env); got != tc.want {
			t.Errorf("%s: UnderDirectory = %v want %v", name, got, tc.want)
		}
	}
}
