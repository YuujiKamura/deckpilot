package cmd

import (
	"strings"
	"testing"
)

func TestParseRoleDuration(t *testing.T) {
	cases := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"30s", 30, false},
		{"15m", 900, false},
		{"2h", 7200, false},
		{"7d", 7 * 86400, false},
		{"0", 0, false},
		{"0s", 0, false},
		{"1h30m", 5400, false},
		{"", 0, true},
		{"-5m", 0, true},
		{"-1d", 0, true},
		{"d", 0, true},
		{"500ms", 0, true},
		{"notaduration", 0, true},
	}

	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := parseRoleDuration(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseRoleDuration(%q) = %d, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRoleDuration(%q) unexpected err: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("parseRoleDuration(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseRoleSetArgsAllFlags(t *testing.T) {
	args := []string{
		"ci-watcher",
		"--session", "deck-1",
		"--tab=id=t_003",
		"--interval", "30m",
		"--gate", "gh run list --status failure",
		"--gate-timeout=20s",
		"--prompt", "Inspect failed run: {{gate_output}}",
		"--max-knocks", "10",
		"--cwd", `C:\repo`,
		"--agent", "codex",
		"--desc", "Watches CI runs",
		"--json",
	}

	role, asJSON, err := parseRoleSetArgs(args)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !asJSON {
		t.Fatalf("expected asJSON=true")
	}
	if !role.Enabled {
		t.Fatalf("expected Enabled=true by default")
	}
	if role.Name != "ci-watcher" ||
		role.Session != "deck-1" ||
		role.Tab != "id=t_003" ||
		role.IntervalSec != 1800 ||
		role.GateCmd != "gh run list --status failure" ||
		role.GateTimeoutSec != 20 ||
		role.KnockPrompt != "Inspect failed run: {{gate_output}}" ||
		role.MaxKnocks != 10 ||
		role.WorkDir != `C:\repo` ||
		role.AgentCmd != "codex" ||
		role.Description != "Watches CI runs" {
		t.Fatalf("parsed role mismatch: %+v", role)
	}
}

func TestParseRoleSetArgsPaused(t *testing.T) {
	role, asJSON, err := parseRoleSetArgs([]string{"nightly", "--interval", "7d", "--paused"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if asJSON {
		t.Fatalf("expected asJSON=false")
	}
	if role.Enabled {
		t.Fatalf("expected Enabled=false when --paused is set")
	}
	if role.IntervalSec != 7*86400 {
		t.Fatalf("IntervalSec = %d, want %d", role.IntervalSec, 7*86400)
	}
}

func TestParseRoleSetArgsErrors(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"missing name", []string{"--session", "s1"}, "usage:"},
		{"invalid name", []string{"BadName"}, "invalid role name"},
		{"invalid interval", []string{"r1", "--interval", "bogus"}, "--interval"},
		{"invalid gate timeout", []string{"r1", "--gate-timeout", "-5s"}, "--gate-timeout"},
		{"negative max knocks", []string{"r1", "--max-knocks", "-1"}, "--max-knocks"},
		{"non-int max knocks", []string{"r1", "--max-knocks", "abc"}, "--max-knocks"},
		{"unknown flag", []string{"r1", "--nope"}, "unknown flag"},
		{"missing flag value", []string{"r1", "--session"}, "requires a value"},
		{"extra positional", []string{"r1", "r2"}, "unexpected extra argument"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parseRoleSetArgs(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("parseRoleSetArgs(%v) err = %v, want substring %q", tc.args, err, tc.wantSub)
			}
		})
	}
}

func TestBuildRoleAgentCommand(t *testing.T) {
	t.Run("agy default model", func(t *testing.T) {
		_, cmdLine, err := buildRoleAgentCommand("agy", "")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !strings.Contains(cmdLine, "agy") || !strings.Contains(cmdLine, "--model gemini-4-argon-low") {
			t.Fatalf("got %q, want agy with default model", cmdLine)
		}
	})

	t.Run("agy model override replaces default", func(t *testing.T) {
		_, cmdLine, err := buildRoleAgentCommand("agy", "gemini-4-pro")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if strings.Contains(cmdLine, "gemini-4-argon-low") {
			t.Fatalf("old default model was not replaced: %q", cmdLine)
		}
		if !strings.Contains(cmdLine, "--model gemini-4-pro") {
			t.Fatalf("got %q, want --model gemini-4-pro", cmdLine)
		}
	})

	t.Run("claude with model appends flag", func(t *testing.T) {
		_, cmdLine, err := buildRoleAgentCommand("claude", "sonnet")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !strings.Contains(cmdLine, "--dangerously-skip-permissions") || !strings.Contains(cmdLine, "--model sonnet") {
			t.Fatalf("got %q", cmdLine)
		}
	})

	t.Run("empty agent errors", func(t *testing.T) {
		if _, _, err := buildRoleAgentCommand("", "sonnet"); err == nil {
			t.Fatalf("expected error for empty agent")
		}
	})

	t.Run("parse --model flag", func(t *testing.T) {
		r, _, err := parseRoleSetArgs([]string{"chief", "--agent", "agy", "--model", "gemini-4-argon-low"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if r.AgentCmd != "agy" || r.Model != "gemini-4-argon-low" {
			t.Fatalf("got agent=%q model=%q", r.AgentCmd, r.Model)
		}
	})

	t.Run("parse --label and --system-prompt-file", func(t *testing.T) {
		r, _, err := parseRoleSetArgs([]string{"chief", "--label", "指揮官・スキル整理", "--system-prompt-file", `C:\roles\chief.md`})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if r.Label != "指揮官・スキル整理" || r.SystemPromptFile != `C:\roles\chief.md` {
			t.Fatalf("got label=%q prompt=%q", r.Label, r.SystemPromptFile)
		}
	})

	t.Run("applyRoleIdentityToAgent injects claude system prompt and name", func(t *testing.T) {
		def, _, err := buildRoleAgentCommand("claude", "")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		_, cmdLine := applyRoleIdentityToAgent(def, "規制図作成", `C:\Users\yuuji\.deckpilot\roles\higashi1-kiseizu.system.md`)
		if !strings.Contains(cmdLine, "--append-system-prompt-file") || !strings.Contains(cmdLine, "higashi1-kiseizu.system.md") {
			t.Fatalf("missing --append-system-prompt-file in %q", cmdLine)
		}
		if !strings.Contains(cmdLine, "-n 規制図作成") && !strings.Contains(cmdLine, `-n "規制図作成"`) {
			t.Fatalf("missing -n label in %q", cmdLine)
		}
	})
}
