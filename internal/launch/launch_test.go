package launch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/conversation"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/mcpreg"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

func TestMain(m *testing.M) {
	tmux.ConfigFile = os.DevNull
	os.Exit(m.Run())
}

func TestPromptInjectsDirectiveOnlyForAutoNamedWithPrompt(t *testing.T) {
	withDirective := Prompt("", "build the api", true)
	if !strings.HasPrefix(withDirective, RenameDirective+"\n\n") || !strings.HasSuffix(withDirective, "build the api") {
		t.Fatalf("auto-named prompt should carry the directive, got %q", withDirective)
	}
	named := Prompt("", "build the api", false)
	if !strings.HasPrefix(named, RenameAvailableNote+"\n\n") || !strings.HasSuffix(named, "build the api") {
		t.Fatalf("custom-named prompt should note rename is optional later, got %q", named)
	}
	if strings.Contains(named, "Run rename only this once") || strings.HasPrefix(named, RenameDirective) {
		t.Fatalf("custom-named prompt must not force a rename, got %q", named)
	}
	if got := Prompt("", "", true); got != "" {
		t.Fatalf("promptless session should stay clean, got %q", got)
	}
	if got := Prompt("", "/compact keep the api notes", true); got != "/compact keep the api notes" {
		t.Fatalf("slash-command prompt should stay clean, got %q", got)
	}
	if got := Prompt("", "/compact keep the api notes", false); got != "/compact keep the api notes" {
		t.Fatalf("named slash-command prompt should stay clean, got %q", got)
	}
}

func TestWithPromptComposesPerToolStyle(t *testing.T) {
	flagged := config.Tool{Command: "opencode", PromptFlag: "--prompt"}
	if got := WithPrompt(flagged, flagged.Command, "do it"); got != "opencode --prompt 'do it'" {
		t.Fatalf("flagged compose = %q", got)
	}
	bare := config.Tool{Command: "cat"}
	if got := WithPrompt(bare, bare.Command, "do it"); got != "cat 'do it'" {
		t.Fatalf("bare compose = %q", got)
	}
	if got := WithPrompt(bare, bare.Command, ""); got != "cat" {
		t.Fatalf("empty prompt should leave the command untouched, got %q", got)
	}
	sent := config.Tool{Command: "hermes --cli", PromptMode: "send"}
	if got := WithPrompt(sent, sent.Command, "do it"); got != sent.Command {
		t.Fatalf("send-mode prompt changed launch command to %q", got)
	}
}

func TestAssembleRoutesPromptAndDirective(t *testing.T) {
	flagged := config.Tool{Command: "claude", PromptFlag: "-p", SessionIDFlag: "--session-id"}
	plan := Assemble("claude", flagged, "build the api", true, true)
	if !strings.HasPrefix(plan.Command, "claude -p '"+RenameDirective) {
		t.Fatalf("auto-named flagged command = %q", plan.Command)
	}
	if plan.AgentSessionID == "" || !strings.Contains(plan.Command, "--session-id "+plan.AgentSessionID) {
		t.Fatalf("command should carry the chosen session id, got %q", plan.Command)
	}
	if len(plan.PendingInputs) != 0 {
		t.Fatalf("an embeddable directive needs no pending input, got %v", plan.PendingInputs)
	}

	deferred := Assemble("claude", flagged, "/compact the notes", true, true)
	if len(deferred.PendingInputs) != 1 || deferred.PendingInputs[0] != DeferredRenameDirective {
		t.Fatalf("slash-command launch should defer the directive, got %v", deferred.PendingInputs)
	}

	sent := config.Tool{Command: "hermes", PromptMode: "send"}
	typed := Assemble("hermes", sent, "build the api", false, true)
	if typed.Command != "hermes" {
		t.Fatalf("send-mode command = %q", typed.Command)
	}
	if len(typed.PendingInputs) != 1 || !strings.HasSuffix(typed.PendingInputs[0], "build the api") {
		t.Fatalf("send-mode prompt should be typed in, got %v", typed.PendingInputs)
	}
	if typed.AgentSessionID != "" {
		t.Fatalf("a tool without a session-id flag must not get one, got %q", typed.AgentSessionID)
	}
}

func TestAssembleNotesCoordinationOnlyForToolsWithoutMCP(t *testing.T) {
	for _, mode := range []struct {
		proactive bool
		note      string
	}{
		{proactive: true, note: ProactiveCoordinationNote},
		{proactive: false, note: OnRequestCoordinationNote},
	} {
		noClient := config.Tool{Command: "pi", PromptFlag: "-p"}
		carried := Assemble("pi", noClient, "build the api", false, mode.proactive)
		if !strings.Contains(carried.Command, mode.note) {
			t.Fatalf("a tool with no MCP client should be pointed at the subcommands, got %q", carried.Command)
		}
		if len(carried.PendingInputs) != 0 {
			t.Fatalf("a note the prompt carried needs no pending input, got %v", carried.PendingInputs)
		}

		withClient := config.Tool{Command: "claude", PromptFlag: "-p"}
		if plan := Assemble("claude", withClient, "build the api", false, mode.proactive); strings.Contains(plan.Command, mode.note) {
			t.Fatalf("a tool whose MCP tool descriptions say this already must not repeat it, got %q", plan.Command)
		}

		commandCode := Assemble("command-code", config.Tool{Command: "cmd"}, "build the api", false, mode.proactive)
		if strings.Contains(commandCode.Command, mode.note) {
			t.Fatalf("command-code registers MCP on spawn, so it must not get the subcommand note, got %q", commandCode.Command)
		}

		deferred := Assemble("pi", noClient, "/compact the notes", true, mode.proactive)
		if len(deferred.PendingInputs) != 2 ||
			deferred.PendingInputs[0] != DeferredRenameDirective || deferred.PendingInputs[1] != mode.note {
			t.Fatalf("a launch needing both should queue them in reading order, got %v", deferred.PendingInputs)
		}

		promptless := Assemble("pi", noClient, "", false, mode.proactive)
		if promptless.Command != noClient.Command {
			t.Fatalf("a promptless launch command should stay clean, got %q", promptless.Command)
		}
		if len(promptless.PendingInputs) != 1 || promptless.PendingInputs[0] != mode.note {
			t.Fatalf("a prompt that cannot carry the note should queue it, got %v", promptless.PendingInputs)
		}
	}
}

func TestReviveCommandResumesTheConversationItHeld(t *testing.T) {
	full := config.Tool{
		Command:           "claude",
		ReviveCommand:     "claude --continue",
		ResumeByIDCommand: "claude --resume {id}",
	}
	picker := full
	picker.ResumePickerCommand = "claude --resume"
	for _, tc := range []struct {
		name           string
		tool           config.Tool
		agentSessionID string
		want           string
	}{
		{"a captured id resumes that conversation", full, "abc-123", "claude --resume 'abc-123'"},
		{"no captured id falls back to the newest one", full, "", "claude --continue"},
		{"no captured id with a picker opens it", picker, "", "claude --resume"},
		{"a captured id wins over the picker", picker, "abc-123", "claude --resume 'abc-123'"},
		{"a tool with no revive of its own starts fresh", config.Tool{Command: "pi"}, "abc-123", "pi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReviveCommand(tc.tool, tc.agentSessionID); got != tc.want {
				t.Fatalf("ReviveCommand = %q, want %q", got, tc.want)
			}
		})
	}
}

// A conversation id is read from the agent CLI's own store, so it is not
// ours to trust. Spliced raw it would need no quote to break out of: a
// semicolon ends the resume command and starts whatever follows.
func TestReviveCommandQuotesAnIDThatSpellsAnotherCommand(t *testing.T) {
	tool := config.Tool{ResumeByIDCommand: "codex resume {id}"}
	// A POSIX single-quoted string escapes a quote by closing, escaping and
	// reopening; a PowerShell one escapes it by doubling.
	closingQuote := `codex resume 'abc'\''; touch pwned; echo '\'''`
	if runtime.GOOS == "windows" {
		closingQuote = `codex resume 'abc''; touch pwned; echo '''`
	}
	for _, tc := range []struct{ name, id, want string }{
		{"a command after a semicolon", `abc; touch pwned`, `codex resume 'abc; touch pwned'`},
		{"an id closing the quote itself", `abc'; touch pwned; echo '`, closingQuote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReviveCommand(tool, tc.id); got != tc.want {
				t.Fatalf("ReviveCommand = %q, want %q", got, tc.want)
			}
		})
	}
}

// The quoting has to hold against a real shell, not just against a string
// comparison: the revive command reaches one through tmux.
func TestReviveCommandKeepsACapturedIDOutOfTheShell(t *testing.T) {
	// The fixture leans on POSIX echo printing its arguments on one line and
	// on touch; PowerShell's echo prints one argument per line.
	testenv.SkipPOSIXShell(t)
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "pwned")
	id := `abc; touch ` + marker

	command := ReviveCommand(config.Tool{ResumeByIDCommand: "echo resume {id}"}, id)
	driver, err := tmux.NewWithSocket("amrevivequote")
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	sessID := "revive-quote-probe"
	// Wide enough that the echoed id lands on one row, since a wrapped
	// capture would split the text the assertion looks for.
	if err := driver.Create(sessID, dir, command, map[string]string{}, 400, 24); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _ = driver.Kill(sessID) })

	echoed := "resume " + id
	var pane string
	testenv.WaitFor(10*time.Second, func() bool {
		if _, err := os.Stat(marker); err == nil {
			pane, _ = driver.CapturePane(sessID)
			t.Fatalf("the id ran as a shell command: %s was created; pane:\n%s", marker, strings.TrimSpace(pane))
		}
		pane, _ = driver.CapturePane(sessID)
		return strings.Contains(pane, echoed)
	})
	// Echoing the whole id as one argument is what proves the command ran
	// and the shell read the id as text, rather than nothing having run.
	if !strings.Contains(pane, echoed) {
		t.Fatalf("the resume command never echoed the id as one argument; pane:\n%s", strings.TrimSpace(pane))
	}
}

func TestEnvironmentCarriesSessionIDAndHooks(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())

	plain := config.Tool{Command: "cat"}
	command, env, _, err := Environment(manager, "plain", plain, plain.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	if env[hooks.EnvSessionID] != "abcd1234" {
		t.Fatalf("plain tool env = %v, want session id", env)
	}
	if env[hooks.EnvStatusFile] != "" {
		t.Fatalf("a tool without claude hooks must not get a status file, got %q", env[hooks.EnvStatusFile])
	}
	if command != agentLaunch(manager, plain.Command) {
		t.Fatalf("a tool with no MCP style should launch untouched, got %q", command)
	}

	hooked := config.Tool{Command: "cat", StatusSource: hooks.StatusSourceClaude, MCP: "claude"}
	command, env, _, err = Environment(manager, "hooked", hooked, hooked.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment hooked: %v", err)
	}
	if env[hooks.EnvSessionID] != "abcd1234" || env[hooks.EnvStatusFile] == "" {
		t.Fatalf("hooked tool env = %v, want session id and status file", env)
	}
	want := agentLaunch(manager, "cat --mcp-config "+tmux.ShellQuote(filepath.Join(manager.Dir(), "mcp-claude.json"))+" --settings "+tmux.ShellQuote(manager.SettingsFile("abcd1234")))
	if command != want {
		t.Fatalf("hooked command = %q, want this session's own settings", command)
	}
}

// agentLaunch is the line a row's first launch runs its agent with.
func agentLaunch(manager *hooks.Manager, command string) string {
	if !tracksConversations {
		return command
	}
	agentFile := manager.AgentFile("abcd1234")
	return "sh -c " + tmux.ShellQuote("export "+hooks.EnvAgentPID+"=$$; "+conversation.RecordCommand(agentFile, 0)+"; exec "+command) + "; " + conversation.EndedCommand(agentFile)
}

// skipUntracked skips a test of the conversation wiring a Windows launch
// leaves out.
func skipUntracked(t *testing.T) {
	t.Helper()
	if !tracksConversations {
		t.Skip("this platform's launches wire no conversation report")
	}
}

// The agent replaces the shell that exported and recorded the pid, so it
// runs under that pid whatever shell the line is typed into, the shell the
// line ran in marks the record once the agent has quit, and a shell-only
// launch stays a plain shell.
func TestEnvironmentRefusesACLIOlderThanItsMinimum(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	cli := filepath.Join(t.TempDir(), "old-cli")
	testenv.Must(t, os.WriteFile(cli, []byte("#!/bin/sh\necho 'old-cli 0.1.0'\n"), 0o755))
	manager := hooks.NewManager(t.TempDir())
	tool := config.Tool{Command: cli, MinimumVersion: "9.0.0", MCP: mcpreg.StyleNone}

	_, _, _, err := Environment(manager, "old", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	var outdated config.OutdatedToolError
	if !errors.As(err, &outdated) || outdated.Installed != "0.1.0" || outdated.Minimum != "9.0.0" {
		t.Fatalf("err = %v, want the launch refused for 0.1.0", err)
	}
}

func TestEnvironmentRunsTheAgentUnderThePIDItExports(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	manager := hooks.NewManager(t.TempDir())
	probe := config.Tool{Command: "sh -c 'echo $$ $" + hooks.EnvAgentPID + "'", MCP: mcpreg.StyleNone}
	command, _, _, err := Environment(manager, "probe", probe, probe.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	out, err := exec.Command("bash", "-c", "bash -c "+tmux.ShellQuote(command)).Output()
	if err != nil {
		t.Fatalf("run %q: %v", command, err)
	}
	pids := strings.Fields(string(out))
	if len(pids) != 2 || pids[0] != pids[1] {
		t.Fatalf("agent pid and exported pid = %q, want one pid twice", out)
	}
	if agent, found, err := conversation.ReadAgent(manager.AgentFile("abcd1234")); err != nil || !found || strconv.Itoa(agent.PID) != pids[0] || agent.Launch != 0 || !agent.Ended {
		t.Fatalf("recorded agent = %+v %v %v, want pid %s of launch 0, ended", agent, found, err, pids[0])
	}

	prompt := "it's \"quoted\" $HOME `date` \\n\nsecond line"
	echo := config.Tool{Command: `sh -c 'printf "%s" "$1"' sh`, MCP: mcpreg.StyleNone}
	command, _, _, err = Environment(manager, "echo", echo, WithPrompt(echo, echo.Command, prompt), "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	if out, err := exec.Command("bash", "-c", command).Output(); err != nil || string(out) != prompt {
		t.Fatalf("the agent got prompt %q, %v; want %q", out, err, prompt)
	}

	shell := config.Tool{Command: "", MCP: mcpreg.StyleNone}
	if command, env, _, err := Environment(manager, "terminal", shell, shell.Command, "abcd1234", t.TempDir(), time.Time{}, nil, ""); err != nil || command != "" || env != nil {
		t.Fatalf("shell launch = %q, %v, %v; want no command and no env, so tmux keeps its login shell", command, env, err)
	}
	profile := map[string]string{"AM_SECRET": "s3cret"}
	if command, env, _, err := Environment(manager, "terminal", shell, shell.Command, "abcd1234", t.TempDir(), time.Time{}, profile, ""); err != nil || command != "" || env[hooks.EnvSessionID] != "abcd1234" || env["AM_SECRET"] != "s3cret" {
		t.Fatalf("profiled shell launch = %q, %v, %v; want no command and the session and profile env", command, env, err)
	}
}

// A model a CLI reads from its environment rides on the launch's own
// environment, beside the session's.
func TestEnvironmentCarriesTheChoicesEnvironment(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())
	tool := config.Tool{Command: "cat", ModelEnv: `PICKED={"model":{model}}`, MCP: mcpreg.StyleNone}.WithChoice(config.Choice{Model: "big"})
	command, env, _, err := Environment(manager, "plain", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	if env["PICKED"] != `{"model":"big"}` || env[hooks.EnvSessionID] != "abcd1234" || command != agentLaunch(manager, "cat") {
		t.Fatalf("launch = %q %v, want cat with the model in the environment", command, env)
	}
}

// The launch the agent is told it belongs to is the one its row is stamped
// with: 0 for a row's first launch, which leaves agent_launched_at unset.
func TestEnvironmentNamesTheLaunch(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())
	plain := config.Tool{Command: "cat"}
	_, env, _, err := Environment(manager, "plain", plain, plain.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	if env[hooks.EnvLaunch] != "0" {
		t.Fatalf("first launch env = %v, want launch 0", env)
	}
	launchedAt := time.Unix(1700000000, 123456789)
	_, env, _, err = Environment(manager, "plain", plain, plain.Command, "abcd1234", t.TempDir(), launchedAt, nil, "")
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	if want := strconv.FormatInt(store.LaunchStamp(launchedAt), 10); env[hooks.EnvLaunch] != want {
		t.Fatalf("relaunch env = %v, want launch %s", env, want)
	}
}

func TestEnvironmentExportsTheProfileUnderTheManagersOwn(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())
	profile := map[string]string{"CLAUDE_CONFIG_DIR": "/home/me/.claude.work", hooks.EnvSessionID: "spoofed"}
	for _, tool := range []struct {
		name string
		tool config.Tool
	}{
		{"plain", config.Tool{Command: "cat"}},
		{"hooked", config.Tool{Command: "cat", StatusSource: hooks.StatusSourceClaude}},
		{"terminal", config.Tool{Shell: true}},
	} {
		_, env, _, err := Environment(manager, tool.name, tool.tool, tool.tool.Command, "abcd1234", t.TempDir(), time.Time{}, profile, "")
		if err != nil {
			t.Fatalf("%s: Environment: %v", tool.name, err)
		}
		if env["CLAUDE_CONFIG_DIR"] != "/home/me/.claude.work" || env[hooks.EnvSessionID] != "abcd1234" {
			t.Fatalf("%s: env = %v, want the profile's variable and the manager's session id", tool.name, env)
		}
	}
	if profile[hooks.EnvSessionID] != "spoofed" {
		t.Fatal("Environment wrote into the profile it was handed")
	}
}

func TestEnvironmentWiresTheSessionReport(t *testing.T) {
	skipUntracked(t)
	t.Setenv("OPENCODE_CLI_CONFIG_CONTENT", "")
	t.Setenv("OPENCODE_CONFIG_DIR", t.TempDir())
	manager := hooks.NewManager(t.TempDir())

	pi := config.Tool{Command: "cat", ModelArgs: "--model {model}", SessionReport: "pi", MCP: mcpreg.StyleNone}.WithChoice(config.Choice{Model: "big"})
	command, _, _, err := Environment(manager, "pi", pi, pi.Command+" --session-id abc", "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment pi: %v", err)
	}
	if want := agentLaunch(manager, "cat --model 'big' --session-id abc -e "+tmux.ShellQuote(filepath.Join(manager.Dir(), "agent-manager-pi.ts"))); command != want {
		t.Fatalf("pi command = %q, want %q", command, want)
	}

	opencode := config.Tool{Command: "cat", SessionReport: "opencode", MCP: mcpreg.StyleNone}
	command, env, _, err := Environment(manager, "opencode", opencode, opencode.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment opencode: %v", err)
	}
	plugin := `{"plugins":["file://` + filepath.ToSlash(filepath.Join(manager.Dir(), "agent-manager-opencode")) + `"]}`
	if command != agentLaunch(manager, "cat") || env["OPENCODE_CLI_CONFIG_CONTENT"] != plugin {
		t.Fatalf("opencode launch = %q %v, want the plugin in the environment", command, env)
	}

	t.Setenv("OPENCODE_CLI_CONFIG_CONTENT", `{"plugins":["theirs"]}`)
	_, env, _, err = Environment(manager, "opencode", opencode, opencode.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment opencode: %v", err)
	}
	if want := strings.Replace(plugin, `["`, `["theirs","`, 1); env["OPENCODE_CLI_CONFIG_CONTENT"] != want {
		t.Fatalf("a user's own plugins must ride along, got %v", env)
	}
}

func TestEnvironmentReportsClaudeConversationsThroughItsSettings(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())
	for _, tc := range []struct {
		report string
		want   bool
	}{{"claude", true}, {"none", false}} {
		tool := config.Tool{Command: "cat", StatusSource: hooks.StatusSourceClaude, MCP: mcpreg.StyleNone, SessionReport: tc.report}
		if _, _, _, err := Environment(manager, "claude", tool, tool.Command, "abcd1234", t.TempDir(), time.Unix(5, 0), nil, ""); err != nil {
			t.Fatalf("Environment: %v", err)
		}
		raw, err := os.ReadFile(manager.SettingsFile("abcd1234"))
		if err != nil {
			t.Fatalf("read settings: %v", err)
		}
		want := tc.want && tracksConversations
		if got := strings.Contains(string(raw), " track-conversation --tool claude --key session_id --source source"); got != want {
			t.Fatalf("session_report %q: settings report the conversation = %v, want %v:\n%s", tc.report, got, want, raw)
		}
		if !strings.Contains(string(raw), `"`+hooks.EnvLaunch+`": "5000000000"`) {
			t.Fatalf("settings do not carry the launch:\n%s", raw)
		}
	}
}

func TestEnvironmentSetsGrokTerminalTheme(t *testing.T) {
	for _, source := range []string{"HOME", "GROK_HOME"} {
		t.Run(source, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			// os.UserHomeDir reads USERPROFILE on Windows.
			t.Setenv("USERPROFILE", home)
			t.Setenv("GROK_HOME", "")
			dir := filepath.Join(home, ".grok")
			if source == "GROK_HOME" {
				dir = t.TempDir()
				t.Setenv("GROK_HOME", dir)
			}
			grok := config.Tool{Command: "cat", MCP: mcpreg.StyleNone}
			if _, _, _, err := Environment(hooks.NewManager(t.TempDir()), "grok", grok, grok.Command, "abcd1234", t.TempDir(), time.Time{}, nil, ""); err != nil {
				t.Fatalf("Environment grok: %v", err)
			}
			written, err := os.ReadFile(filepath.Join(dir, "config.toml"))
			if err != nil {
				t.Fatalf("grok config: %v", err)
			}
			if !strings.Contains(string(written), "theme = \"terminal\"") || !strings.Contains(string(written), "terminal_theme = true") {
				t.Fatalf("grok config = %q", written)
			}
		})
	}
}

func TestEnvironmentKeepsGrokOffTheSharedLeader(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GROK_HOME", "")
	grok := config.Tool{Command: "cat", MCP: mcpreg.StyleNone}
	manager := hooks.NewManager(t.TempDir())
	command, _, _, err := Environment(manager, "grok", grok, "cat --resume abc", "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment grok: %v", err)
	}
	if command != agentLaunch(manager, "cat --resume abc --no-leader") {
		t.Fatalf("grok command = %q, want every launch line to force a local agent", command)
	}
}

func TestCodexLaunchesSkipTheSharedServer(t *testing.T) {
	codex := config.Tool{Command: "cat", MCP: mcpreg.StyleNone}
	manager := hooks.NewManager(t.TempDir())
	command, _, _, err := Environment(manager, "codex", codex, "cat resume abc", "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("Environment codex: %v", err)
	}
	if command != agentLaunch(manager, "cat resume abc --no-daemon") {
		t.Fatalf("codex command = %q, want every launch line to run its own server", command)
	}
}

func TestAssembleCarriesTheDirectiveOverAPastedImagePath(t *testing.T) {
	flagged := config.Tool{Command: "claude", PromptFlag: "-p"}
	prompt := "/var/folders/_b/T/agent-manager-pastes/paste-268.png why is this session working?"
	plan := Assemble("claude", flagged, prompt, true, true)
	if len(plan.PendingInputs) != 0 {
		t.Fatalf("a prompt led by an image path is no slash command, got %v", plan.PendingInputs)
	}
	if !strings.Contains(plan.Command, RenameDirective) || !strings.Contains(plan.Command, prompt) {
		t.Fatalf("directive should ride the prompt, got %q", plan.Command)
	}
	if DirectiveEmbeddable("/compact") || DirectiveEmbeddable("/land-pr now") {
		t.Fatal("a slash command must still open its own message")
	}
}

func fakeCrush(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'crush version v1.0.0'; exit 0; fi\nexec sleep 30\n"
	testenv.Must(t, os.WriteFile(filepath.Join(bin, "crush"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
}

func TestCrushLaunchStartsWithIdleHookStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake crush executable is a shell script")
	}
	fakeCrush(t)
	cfg, err := config.Default()
	testenv.Must(t, err)
	tool := cfg.Tools["crush"]
	manager := hooks.NewManager(t.TempDir())
	command, env, _, err := Environment(manager, "crush", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if command != agentLaunch(manager, "crush") {
		t.Fatalf("command = %q, want no Claude settings flag", command)
	}
	data, err := os.ReadFile(env["AGENT_MANAGER_STATUS_FILE"])
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "idle" {
		t.Fatalf("initial status = %q want idle", data)
	}
}

func TestCrushLaunchReturnsAnIdleStatusWriteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake crush executable is a shell script")
	}
	fakeCrush(t)
	cfg, err := config.Default()
	testenv.Must(t, err)
	tool := cfg.Tools["crush"]
	manager := hooks.NewManager(t.TempDir())
	testenv.Must(t, os.MkdirAll(manager.Dir(), 0o755))
	testenv.Must(t, os.Mkdir(manager.StatusFile("abcd1234"), 0o700))
	if _, _, _, err := Environment(manager, "crush", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, ""); err == nil {
		t.Fatal("Environment succeeded with a directory at the idle status path")
	}
}

func TestCrushLaunchWithoutConversationTrackingWritesNoIdleStatus(t *testing.T) {
	if tracksConversations {
		t.Skip("conversation tracking is enabled on this platform")
	}
	bin := t.TempDir()
	// npm installs a .ps1 beside every .cmd; a batch shim alone fails
	// installation validation.
	for _, name := range []string{"crush.cmd", "crush.ps1"} {
		testenv.Must(t, os.WriteFile(filepath.Join(bin, name), nil, 0o755))
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	tool := config.Tool{Command: "crush", SessionReport: "crush"}
	manager := hooks.NewManager(t.TempDir())
	_, env, _, err := Environment(manager, "crush", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	testenv.Must(t, err)
	if env["AGENT_MANAGER_STATUS_FILE"] != "" {
		t.Fatalf("status path = %q, want tracking disabled", env["AGENT_MANAGER_STATUS_FILE"])
	}
	if _, err := os.Stat(manager.StatusFile("abcd1234")); !os.IsNotExist(err) {
		t.Fatalf("idle status exists with tracking disabled: %v", err)
	}
}

// heldCrushLock writes the crushrc an earlier launch fitted with its
// reporting block, keeps another writer on its lock for the whole test, and
// points a Crush launch at that directory. It answers the crushrc's path.
func heldCrushLock(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	testenv.Must(t, os.WriteFile(filepath.Join(bin, "crush"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	config := t.TempDir()
	t.Setenv("CRUSH_GLOBAL_CONFIG", config)
	crushrc := filepath.Join(config, "crushrc")
	testenv.Must(t, os.WriteFile(crushrc, []byte("# Begin agent-manager conversation reporting\nhook add SessionStart --name agent-manager --command old\n# End agent-manager conversation reporting\n"), 0o600))
	unlock, err := atomicfile.Lock(context.Background(), crushrc)
	testenv.Must(t, err)
	t.Cleanup(func() { testenv.Must(t, unlock()) })
	return crushrc
}

// The block an earlier launch installed outlives a launch that could not be
// wired: the held lock kept the manager from touching it.
func assertEarlierBlockUntouched(t *testing.T, crushrc string) {
	t.Helper()
	data, err := os.ReadFile(crushrc)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "# Begin agent-manager conversation reporting\nhook add SessionStart --name agent-manager --command old\n# End agent-manager conversation reporting\n" {
		t.Fatalf("the reporting block an earlier launch installed was changed: %q", data)
	}
}

// A lock another writer holds for the whole registration starts the session
// without the tools, and without making the hooks wait on the same holder.
// No status line stays behind for a launch whose hooks will never write.
func TestCrushLaunchStartsWithoutToolsWhileTheLockIsHeld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake crush executable is a shell script")
	}
	crushrc := heldCrushLock(t)
	savedRegistration, savedWait := mcpreg.RegistrationTimeout, sessionreport.LockWait
	mcpreg.RegistrationTimeout, sessionreport.LockWait = 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { mcpreg.RegistrationTimeout, sessionreport.LockWait = savedRegistration, savedWait })
	tool := config.Tool{Command: "crush", SessionReport: "crush"}
	manager := hooks.NewManager(t.TempDir())
	testenv.Must(t, os.MkdirAll(manager.Dir(), 0o755))
	testenv.Must(t, os.WriteFile(manager.StatusFile("abcd1234"), []byte(status.Idle), 0o644))
	started := time.Now()
	command, env, warning, err := Environment(manager, "crush", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	testenv.Must(t, err)
	if !strings.Contains(warning, "crush MCP registration did not finish within 300ms") {
		t.Fatalf("warning = %q, want the registration's deadline", warning)
	}
	if want := asAgentProcess(manager.AgentFile("abcd1234"), store.LaunchStamp(time.Time{}), sessionreport.Unwired("crush", agentCommand("crush"), "crush MCP registration did not finish within 300ms")); command != want {
		t.Fatalf("command = %q, want the pane's notice naming the registration's deadline, not a second wait", command)
	}
	if _, set := env[hooks.EnvStatusFile]; set {
		t.Fatalf("an unwired launch was given the status file %q", env[hooks.EnvStatusFile])
	}
	if _, err := os.Stat(manager.StatusFile("abcd1234")); !os.IsNotExist(err) {
		t.Fatalf("an earlier launch's status line outlived an unwired launch: %v", err)
	}
	if waited := time.Since(started); waited > 2*time.Second {
		t.Fatalf("the launch waited %s on the lock", waited)
	}
	assertEarlierBlockUntouched(t, crushrc)
}

// With the tools off only the hooks wait on the lock, and a held one starts
// the session unwired the same way, with nothing to warn about.
func TestCrushLaunchStartsUnwiredWhileOnlyTheHooksLockIsHeld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake crush executable is a shell script")
	}
	crushrc := heldCrushLock(t)
	saved := sessionreport.LockWait
	sessionreport.LockWait = 300 * time.Millisecond
	t.Cleanup(func() { sessionreport.LockWait = saved })
	tool := config.Tool{Command: "crush", SessionReport: "crush", MCP: mcpreg.StyleNone}
	manager := hooks.NewManager(t.TempDir())
	command, env, warning, err := Environment(manager, "crush", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	testenv.Must(t, err)
	if warning != "" {
		t.Fatalf("warning = %q, want none with the tools off", warning)
	}
	if want := asAgentProcess(manager.AgentFile("abcd1234"), store.LaunchStamp(time.Time{}), sessionreport.Unwired("crush", agentCommand("crush"), "crush's configuration stayed locked for 300ms")); command != want {
		t.Fatalf("command = %q, want the pane's notice naming the lock: %q", command, want)
	}
	if _, set := env[hooks.EnvStatusFile]; set {
		t.Fatalf("an unwired launch was given the status file %q", env[hooks.EnvStatusFile])
	}
	if _, err := os.Stat(manager.StatusFile("abcd1234")); !os.IsNotExist(err) {
		t.Fatalf("an unwired launch wrote a status line: %v", err)
	}
	assertEarlierBlockUntouched(t, crushrc)
}

func TestMuseLaunchAndRevive(t *testing.T) {
	cfg, err := config.Default()
	testenv.Must(t, err)
	tool := cfg.Tools["muse"]
	plan := Assemble("muse", tool, "fix the bug", false, true)
	// Muse carries the MCP tools, whose descriptions stand in for the note.
	if !strings.HasPrefix(plan.Command, "muse '") || strings.Contains(plan.Command, ProactiveCoordinationNote) || !strings.Contains(plan.Command, "fix the bug") {
		t.Fatalf("launch = %+v", plan)
	}
	if plan.AgentSessionID != "" || len(plan.PendingInputs) != 0 {
		t.Fatalf("unexpected session flag or deferred prompt: %+v", plan)
	}
	if got := ReviveCommand(tool, "session-id"); got != "muse resume 'session-id'" {
		t.Fatal(got)
	}
	if got := ReviveCommand(tool, ""); got != "muse resume" {
		t.Fatal(got)
	}
}

func TestAntigravityLaunchAndRevive(t *testing.T) {
	cfg, err := config.Default()
	testenv.Must(t, err)
	tool := cfg.Tools["antigravity"]
	plan := Assemble("antigravity", tool, "fix the bug", false, true)
	// agy carries the MCP tools, whose descriptions stand in for the note.
	if !strings.HasPrefix(plan.Command, "agy -i '") || !strings.Contains(plan.Command, "fix the bug") || strings.Contains(plan.Command, ProactiveCoordinationNote) {
		t.Fatalf("launch = %+v", plan)
	}
	if plan.AgentSessionID != "" || len(plan.PendingInputs) != 0 {
		t.Fatalf("unexpected session flag or deferred prompt: %+v", plan)
	}
	if got := ReviveCommand(tool, "0ab14c4d-1cb2-454a-b992-b622e29c0825"); got != "agy --conversation '0ab14c4d-1cb2-454a-b992-b622e29c0825'" {
		t.Fatal(got)
	}
	if got := ReviveCommand(tool, ""); got != "agy" {
		t.Fatal(got)
	}
}

// A CLI that stops answering while the manager registers the MCP server must
// not keep the session from starting: it starts without the agent-manager
// tools, with a warning, and the next launch tries to register again.
func TestEnvironmentStartsWithoutMCPWhenRegistrationTimesOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake grok executable is a shell script")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GROK_HOME", "")
	bin := t.TempDir()
	testenv.Must(t, os.WriteFile(filepath.Join(bin, "grok"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	saved := mcpreg.RegistrationTimeout
	mcpreg.RegistrationTimeout = 300 * time.Millisecond
	t.Cleanup(func() { mcpreg.RegistrationTimeout = saved })

	manager := hooks.NewManager(t.TempDir())
	registering := config.Tool{Command: "cat"}
	command, env, warning, err := Environment(manager, "grok", registering, registering.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatalf("a registration timeout failed the launch: %v", err)
	}
	if !strings.Contains(warning, "grok MCP registration did not finish within 300ms") ||
		!strings.Contains(warning, "without the agent-manager tools") {
		t.Fatalf("warning = %q, want the timeout and what the session lost", warning)
	}
	if env[hooks.EnvSessionID] != "abcd1234" {
		t.Fatalf("env = %v, want the session id", env)
	}
	unregistered := config.Tool{Command: "cat", MCP: mcpreg.StyleNone}
	want, _, quiet, err := Environment(manager, "grok", unregistered, unregistered.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil || quiet != "" {
		t.Fatalf("Environment without MCP = %q, %v", quiet, err)
	}
	if command != want {
		t.Fatalf("command = %q, want the launch without MCP registration %q", command, want)
	}
	if _, err := os.Stat(filepath.Join(manager.Dir(), "mcp-grok-registered")); !os.IsNotExist(err) {
		t.Fatalf("a timed-out registration left a marker: %v", err)
	}
}

// A manager started through a link, as Homebrew on Linux starts it, names
// the link in what it generates: the versioned target the link points at
// is gone after the next upgrade, while the link lives on.
func TestStableExecutableKeepsTheLinkItWasStartedThrough(t *testing.T) {
	exe, link := executableBehindLink(t)
	if got := stableExecutable(exe, link); got != link {
		t.Fatalf("stableExecutable() = %q, want the link %q", got, link)
	}
}

// A path that names something other than the running binary, as a test
// runner or a wrapper leaves argv, still gives the binary itself.
func TestStableExecutableIgnoresAnUnrelatedArgv(t *testing.T) {
	exe, _ := executableBehindLink(t)
	if got := stableExecutable(exe, filepath.Join(t.TempDir(), "missing")); got != exe {
		t.Fatalf("stableExecutable() = %q, want %q", got, exe)
	}
}

// executableBehindLink lays out a versioned binary and a link to it, the
// way a package manager installs one. The names carry the test binary's
// extension so LookPath takes them on Windows.
func executableBehindLink(t *testing.T) (exe, link string) {
	t.Helper()
	self, err := os.Executable()
	testenv.Must(t, err)
	dir := t.TempDir()
	exe = filepath.Join(dir, "0.1.0", "agent-manager"+filepath.Ext(self))
	testenv.Must(t, os.MkdirAll(filepath.Dir(exe), 0o755))
	testenv.Must(t, os.WriteFile(exe, []byte("binary"), 0o755))
	link = filepath.Join(dir, "agent-manager"+filepath.Ext(self))
	if err := os.Symlink(exe, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	return exe, link
}

func TestAssembleResumesEveryAgentCLIByID(t *testing.T) {
	cfg, err := config.Default()
	testenv.Must(t, err)
	for _, name := range cfg.AgentToolNames() {
		tool := cfg.Tools[name]
		want := strings.ReplaceAll(tool.ResumeByIDCommand, "{id}", "'conv-1'")
		if !strings.Contains(tool.ResumeByIDCommand, "{id}") {
			t.Fatalf("%s has no resume_by_id_command to resume with: %q", name, tool.ResumeByIDCommand)
		}
		quiet := AssembleResume(name, tool, "", "conv-1", true, true)
		if quiet.Command != want || quiet.AgentSessionID != "conv-1" || quiet.LaunchPrompt != "" || len(quiet.PendingInputs) != 0 {
			t.Fatalf("%s promptless resume = %+v, want %q and nothing sent", name, quiet, want)
		}
		prompted := AssembleResume(name, tool, "pick up where we left off", "conv-1", false, true)
		if prompted.Command != want || prompted.LaunchPrompt != "" || len(prompted.PendingInputs) != 1 || !strings.HasSuffix(prompted.PendingInputs[0], "pick up where we left off") {
			t.Fatalf("%s prompted resume = %+v, want the prompt typed in", name, prompted)
		}
	}
}

func TestAssembleResumeQueuesTheNotesASlashCommandCannotCarry(t *testing.T) {
	noClient := config.Tool{Command: "pi", ResumeByIDCommand: "pi --session {id}"}
	named := AssembleResume("pi", noClient, "summarize where we are", "conv-1", true, true)
	if len(named.PendingInputs) != 1 || !strings.Contains(named.PendingInputs[0], RenameDirective) || !strings.Contains(named.PendingInputs[0], ProactiveCoordinationNote) {
		t.Fatalf("an auto-named prompted resume should carry its notes, got %q", named.PendingInputs)
	}
	slash := AssembleResume("pi", noClient, "/compact the notes", "conv-1", true, true)
	want := []string{"/compact the notes", DeferredRenameDirective, ProactiveCoordinationNote}
	if !slices.Equal(slash.PendingInputs, want) {
		t.Fatalf("a slash-command resume = %q, want %q", slash.PendingInputs, want)
	}
}

// Crush reads its configuration from a relative root under the session's
// directory, so a directory a caller chose would decide where the manager
// writes its blocks. Such a launch leaves the configuration alone, starts
// without the tools and reports no conversation; a directory the user's own
// session chose is written.
func TestCrushLaunchLeavesARelativeConfigurationToACaller(t *testing.T) {
	for name, tc := range map[string]struct {
		tool, mcp, spawnedBy string
		written              bool
	}{
		"the user's own session":                 {"crush", "crush", "", true},
		"a caller's session":                     {"crush", "crush", "caller-1", false},
		"a caller's session, a tool like Crush":  {"mycrush", "crush", "caller-1", false},
		"a caller's session with MCP turned off": {"crush", "none", "caller-1", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			manager := hooks.NewManager(t.TempDir())
			profile := map[string]string{"CRUSH_GLOBAL_CONFIG": "config"}
			tool := config.Tool{Command: "cat", MCP: tc.mcp, SessionReport: "crush"}
			command, env, warning, err := Environment(manager, tc.tool, tool, tool.Command, "abcd1234", dir, time.Time{}, profile, tc.spawnedBy)
			testenv.Must(t, err)
			_, statErr := os.Stat(filepath.Join(dir, "config", "crushrc"))
			if written := statErr == nil; written != tc.written {
				t.Fatalf("crushrc under the session's directory: written %v want %v, warning %q", written, tc.written, warning)
			}
			if tc.written && warning != "" {
				t.Fatalf("a written configuration warned: %q", warning)
			}
			if !tc.written && !strings.Contains(warning, "the manager wrote nothing there, and the session has what that configuration already holds") {
				t.Fatalf("a configuration left alone warned %q", warning)
			}
			// Whatever the directory's configuration holds, a shared backend
			// would hand the session the identity of the row that started it.
			if got := env["CRUSH_CLIENT_SERVER"]; got != "0" {
				t.Fatalf("local mode is %q, want %q: the session must keep its own row's identity", got, "0")
			}
			if _, reporting := env[hooks.EnvStatusFile]; reporting != (tc.written && tracksConversations) {
				t.Fatalf("status file in the launch's environment: %v want %v", reporting, tc.written && tracksConversations)
			}
			if notice := strings.Contains(command, "configuration was left as it is"); notice != (!tc.written && tracksConversations) {
				t.Fatalf("pane notice present %v want %v, command %q", notice, !tc.written && tracksConversations, command)
			}
		})
	}
}

// Crush's shared backend runs every window's hooks with the environment of
// the terminal that started it, so a later row's reports would name the row
// that started the server. A launch that installs the reporting hooks keeps
// the session in local mode, whether or not it registers the MCP server.
func TestCrushLaunchWithItsHooksKeepsTheSessionInLocalMode(t *testing.T) {
	for name, mcp := range map[string]string{"the MCP server registered": "crush", "no MCP server registered": "none"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
			tool := config.Tool{Command: "cat", MCP: mcp, SessionReport: "crush"}
			_, env, _, err := Environment(hooks.NewManager(t.TempDir()), "crush", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
			testenv.Must(t, err)
			// Registration sets it on every platform; the hooks only where
			// conversations are tracked.
			want := mcp == "crush" || tracksConversations
			if got := env["CRUSH_CLIENT_SERVER"] == "0"; got != want {
				t.Fatalf("local mode set %v want %v", got, want)
			}
		})
	}
}

// A launch with Crush's MCP turned off still reports its conversation and
// writes no MCP declaration, so the tool runs without the server.
func TestCrushLaunchWithoutMCPRegistersNoServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake crush executable is a shell script")
	}
	fakeCrush(t)
	cfg, err := config.Default()
	testenv.Must(t, err)
	tool := cfg.Tools["crush"]
	tool.MCP = "none"
	manager := hooks.NewManager(t.TempDir())
	_, env, _, err := Environment(manager, "crush", tool, tool.Command, "abcd1234", t.TempDir(), time.Time{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("CRUSH_GLOBAL_CONFIG"), "crushrc"))
	if err != nil {
		t.Fatal(err)
	}
	if text := string(data); !strings.Contains(text, "hook add SessionStart --name agent-manager") || strings.Contains(text, "mcp add agent-manager") {
		t.Fatalf("crushrc = %q", text)
	}
	// The hooks still run under the terminal that started a shared backend,
	// so a launch that installs them keeps the session in local mode, with
	// or without the MCP server.
	if env["CRUSH_CLIENT_SERVER"] != "0" {
		t.Fatalf("a launch without MCP left the shared backend on for its hooks: CRUSH_CLIENT_SERVER=%q", env["CRUSH_CLIENT_SERVER"])
	}
}
