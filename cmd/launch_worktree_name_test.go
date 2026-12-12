package cmd

import "testing"

func TestLaunchExecutableName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`C:\tools\codex.exe`, "codex.exe"},
		{`codex`, "codex"},
		{`C:/Program Files/agent.exe`, "agent.exe"},
	} {
		if got := launchExecutableName(tc.in); got != tc.want {
			t.Errorf("launchExecutableName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
