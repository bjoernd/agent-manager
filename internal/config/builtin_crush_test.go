package config

import "testing"

func TestCrushDefaults(t *testing.T) {
	cfg, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := cfg.Tools["crush"]
	if !ok {
		t.Fatal("Crush is not a built-in tool")
	}
	if tool.Command != "crush" || tool.MinimumVersion != "1.0.0" {
		t.Fatalf("Crush launch = %q, minimum version %q", tool.Command, tool.MinimumVersion)
	}
	if tool.SessionReport != "crush" || tool.SessionStore != "" || tool.StatusSource != "claude-hooks" {
		t.Fatalf("Crush conversation tracking = report %q, store %q, status source %q", tool.SessionReport, tool.SessionStore, tool.StatusSource)
	}
	if tool.ResumeByIDCommand != "crush --session {id}" || tool.ReviveCommand != "crush --continue" {
		t.Fatalf("Crush resume = %q, fallback %q", tool.ResumeByIDCommand, tool.ReviveCommand)
	}
	if tool.PromptMode != "send" || tool.ActivityCutoff == "" || tool.InputPlaceholder == "" {
		t.Fatalf("Crush prompt configuration = %+v", tool)
	}
	if tool.MCP != "crush" {
		t.Fatalf("Crush MCP = %q want crush", tool.MCP)
	}
	// The heart of Crush's logo: md-heart, in every Nerd Fonts 3.x release.
	if icon := []rune(tool.Icon); string(icon) != "\U000F02D1" {
		t.Fatalf("Crush agent icon = %q want U+F02D1", tool.Icon)
	}
	if tool.SessionIDFlag != "" || tool.ResumePickerCommand != "" || tool.ForkCommand != "" || tool.ForkKeys != "" {
		t.Fatalf("Crush declares unsupported session controls: %+v", tool)
	}
	if tool.Catalog != "" || tool.CatalogCommand != "" || tool.ModelArgs != "" || tool.EffortArgs != "" || tool.ProfileArgs != "" {
		t.Fatalf("Crush declares unsupported launch choices: %+v", tool)
	}
}
