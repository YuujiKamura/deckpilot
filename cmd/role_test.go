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
