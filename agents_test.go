package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func TestAgentArgPresetHelpers(t *testing.T) {
	if got := agentArgPresetsFor(store.AgentConfig{Command: "claude"}); len(got) == 0 {
		t.Fatal("expected presets for claude")
	}
	if got := agentArgPresetsFor(store.AgentConfig{Command: "/usr/local/bin/claude"}); len(got) == 0 {
		t.Fatal("expected presets for full path claude")
	}
	if got := agentArgPresetsFor(store.AgentConfig{Command: "codex"}); len(got) == 0 {
		t.Fatal("expected presets for codex")
	}
	if got := agentArgPresetsFor(store.AgentConfig{Command: "gemini"}); len(got) == 0 {
		t.Fatal("expected presets for gemini")
	}
	if got := agentArgPresetsFor(store.AgentConfig{Command: "custom-cli"}); len(got) != 0 {
		t.Fatalf("expected no presets for unknown cli, got %d", len(got))
	}

	// Substring trap: --sandbox must not match --dangerously-bypass-approvals-and-sandbox.
	if hasAgentArgPreset("--dangerously-bypass-approvals-and-sandbox", "--sandbox") {
		t.Fatal("--sandbox should not match substring of another flag")
	}

	bypass := claudeArgPresets[0]
	plan := claudeArgPresets[2]
	cont := claudeArgPresets[4]

	args := toggleAgentArgPreset(`--model "claude sonnet"`, bypass, claudeArgPresets)
	if args != `--model "claude sonnet" --permission-mode bypassPermissions` {
		t.Fatalf("unexpected args after adding bypass: %q", args)
	}
	if !hasAgentArgPreset(args, bypass.flag) {
		t.Fatalf("expected bypass preset to be active in %q", args)
	}

	args = toggleAgentArgPreset(args, cont, claudeArgPresets)
	if args != `--model "claude sonnet" --permission-mode bypassPermissions --continue` {
		t.Fatalf("unexpected args after adding continue: %q", args)
	}

	// Selecting another preset in the same group replaces the previous one.
	args = toggleAgentArgPreset(args, plan, claudeArgPresets)
	if args != `--model "claude sonnet" --continue --permission-mode plan` {
		t.Fatalf("unexpected args after switching permission-mode group: %q", args)
	}
	if hasAgentArgPreset(args, bypass.flag) {
		t.Fatalf("bypass should have been replaced by plan in %q", args)
	}

	// Clicking an active preset toggles it off.
	args = toggleAgentArgPreset(args, plan, claudeArgPresets)
	if args != `--model "claude sonnet" --continue` {
		t.Fatalf("unexpected args after toggling plan off: %q", args)
	}
}

func TestSettingsAgentsPresetUI(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	app := &localTerm{
		settings: settingsState{path: settingsPath},
		probes: probeCache{
			agentsProbed: true,
			agentPaths: map[string]string{
				"codex":  "/usr/local/bin/codex",
				"claude": "/usr/local/bin/claude",
			},
		},
	}
	app.probes.agentProbeKey = app.agentProbeKey()
	app.openSettings()
	app.settings.tab = settingsAgentsTab

	view := ui.NewTester(app.view, 960, 760)

	// Toggle Claude Code --permission-mode bypassPermissions on.
	click(t, view, "Claude Code --permission-mode bypassPermissions")
	if got := app.settings.draft.Agents[1].Arguments; got != "--permission-mode bypassPermissions" {
		t.Fatalf("Claude arguments = %q, want --permission-mode bypassPermissions", got)
	}

	// Add --continue alongside it.
	click(t, view, "Claude Code --continue")
	if got := app.settings.draft.Agents[1].Arguments; got != "--permission-mode bypassPermissions --continue" {
		t.Fatalf("Claude arguments = %q, want --permission-mode bypassPermissions --continue", got)
	}

	// Switch to --permission-mode plan (same group replaces bypassPermissions).
	click(t, view, "Claude Code --permission-mode plan")
	if got := app.settings.draft.Agents[1].Arguments; got != "--continue --permission-mode plan" {
		t.Fatalf("Claude arguments after group switch = %q, want --continue --permission-mode plan", got)
	}

	// Clear button clears arguments.
	click(t, view, "Claude Code 清空参数")
	if got := app.settings.draft.Agents[1].Arguments; got != "" {
		t.Fatalf("Claude arguments after clear = %q, want empty", got)
	}

	// Select bypassPermissions again and save.
	click(t, view, "Claude Code --permission-mode bypassPermissions")
	click(t, view, "保存")

	saved, err := store.LoadPreferences(settingsPath, defaultInterfaceSizeString())
	if err != nil {
		t.Fatal(err)
	}
	if saved.AgentArguments[1] != "--permission-mode bypassPermissions" {
		t.Fatalf("saved Claude AgentArguments = %q, want --permission-mode bypassPermissions", saved.AgentArguments[1])
	}
	if len(saved.Agents) < 2 || saved.Agents[1].Arguments != "--permission-mode bypassPermissions" {
		t.Fatalf("saved Agents[1].Arguments = %+v, want --permission-mode bypassPermissions", saved.Agents)
	}
}

func TestDraftExecutableIgnoresLateResults(t *testing.T) {
	updates := make(chan func(), 2)
	app := &localTerm{update: func(f func()) { updates <- f }}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	app.draftExecutable("agent:test", "test", bin)
	first := <-updates
	current := app.draftExecutable("agent:test", "test", filepath.Join(t.TempDir(), "missing"))
	(<-updates)()
	first()
	if !current.ready || current.resolved != "" || app.settings.draftProbes["agent:test"] != current {
		t.Fatalf("unexpected current probe: %+v", current)
	}
}
