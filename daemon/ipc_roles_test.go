package daemon

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func newTestRoleDaemon(t *testing.T) *Daemon {
	t.Helper()
	tmp := t.TempDir()
	origHome := daemonUserHome
	daemonUserHome = func() (string, error) { return tmp, nil }
	t.Cleanup(func() { daemonUserHome = origHome })

	return &Daemon{
		sessions:    make(map[string]string),
		wsURLs:      make(map[string]string),
		appRuntimes: make(map[string]string),
		watchers:    make(map[string]*Watcher),
		lastNotify:  make(map[string]BufferNotification),
		lastUsed:    make(map[string]string),
		roles:       NewRoleStore(),
	}
}

func encodeB64JSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestHandleRoleLifecycle(t *testing.T) {
	d := newTestRoleDaemon(t)

	// LIST when empty
	resp := d.handleRole([]string{"ROLE", "LIST"})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("LIST empty: got %q", resp)
	}
	var list []Role
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &list); err != nil {
		t.Fatalf("LIST empty unmarshal: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("LIST empty: want 0, got %d", len(list))
	}

	// SET
	input := Role{
		Name:           "reviewer",
		Description:    "PR review role",
		Session:        "win-1",
		Tab:            "0",
		IntervalSec:    1800,
		GateCmd:        "git status --porcelain",
		GateTimeoutSec: 10,
		KnockPrompt:    "Check open PRs",
		MaxKnocks:      5,
		WorkDir:        `C:\work\repo`,
		AgentCmd:       "claude",
		Enabled:        true,
	}
	resp = d.handleRole([]string{"ROLE", "SET", encodeB64JSON(t, input)})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("SET: got %q", resp)
	}
	var saved Role
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &saved); err != nil {
		t.Fatalf("SET unmarshal: %v", err)
	}
	if saved.Name != "reviewer" || saved.Session != "win-1" || !saved.Enabled || saved.IntervalSec != 1800 {
		t.Fatalf("SET unexpected role: %+v", saved)
	}

	// LIST after SET
	resp = d.handleRole([]string{"ROLE", "LIST"})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("LIST: got %q", resp)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &list); err != nil {
		t.Fatalf("LIST unmarshal: %v", err)
	}
	if len(list) != 1 || list[0].Name != "reviewer" {
		t.Fatalf("LIST unexpected: %+v", list)
	}

	// GET existing
	resp = d.handleRole([]string{"ROLE", "GET", "reviewer"})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("GET: got %q", resp)
	}
	var got Role
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &got); err != nil {
		t.Fatalf("GET unmarshal: %v", err)
	}
	if got.Description != "PR review role" || got.GateCmd != "git status --porcelain" {
		t.Fatalf("GET unexpected role: %+v", got)
	}

	// GET missing
	resp = d.handleRole([]string{"ROLE", "GET", "missing"})
	if resp != "ERR|role not found: missing\n" {
		t.Fatalf("GET missing: got %q", resp)
	}

	// BIND
	bindPayload := encodeB64JSON(t, map[string]string{
		"session": "win-2",
		"tab":     "id=t_002",
	})
	resp = d.handleRole([]string{"ROLE", "BIND", "reviewer", bindPayload})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("BIND: got %q", resp)
	}
	var bound Role
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &bound); err != nil {
		t.Fatalf("BIND unmarshal: %v", err)
	}
	if bound.Session != "win-2" || bound.Tab != "id=t_002" {
		t.Fatalf("BIND unexpected: %+v", bound)
	}

	// PAUSE
	resp = d.handleRole([]string{"ROLE", "PAUSE", "reviewer"})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("PAUSE: got %q", resp)
	}
	var paused Role
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &paused); err != nil {
		t.Fatalf("PAUSE unmarshal: %v", err)
	}
	if paused.Enabled {
		t.Fatalf("PAUSE expected enabled=false")
	}

	// RESUME
	resp = d.handleRole([]string{"ROLE", "RESUME", "reviewer"})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("RESUME: got %q", resp)
	}
	var resumed Role
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &resumed); err != nil {
		t.Fatalf("RESUME unmarshal: %v", err)
	}
	if !resumed.Enabled {
		t.Fatalf("RESUME expected enabled=true")
	}

	// KNOCK (session not tracked in daemon -> skipped_dead)
	resp = d.handleRole([]string{"ROLE", "KNOCK", "reviewer", "1"})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("KNOCK: got %q", resp)
	}
	var outcome KnockOutcome
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(resp, "OK|"))), &outcome); err != nil {
		t.Fatalf("KNOCK unmarshal: %v", err)
	}
	if outcome.Role != "reviewer" || outcome.Status != "skipped_dead" {
		t.Fatalf("KNOCK unexpected outcome: %+v", outcome)
	}

	// REMOVE
	resp = d.handleRole([]string{"ROLE", "REMOVE", "reviewer"})
	if resp != "OK|removed|reviewer\n" {
		t.Fatalf("REMOVE: got %q", resp)
	}

	// GET after REMOVE
	resp = d.handleRole([]string{"ROLE", "GET", "reviewer"})
	if resp != "ERR|role not found: reviewer\n" {
		t.Fatalf("GET after REMOVE: got %q", resp)
	}
}

func TestHandleRoleInvalidInputs(t *testing.T) {
	uninit := &Daemon{}
	if got := uninit.handleRole([]string{"ROLE", "LIST"}); got != "ERR|role store not initialized\n" {
		t.Fatalf("nil roles: got %q", got)
	}

	d := newTestRoleDaemon(t)

	cases := []struct {
		name    string
		parts   []string
		wantSub string
	}{
		{"too few parts", []string{"ROLE"}, "ERR|usage:"},
		{"unknown subcommand", []string{"ROLE", "NOPE"}, "ERR|unknown role subcommand: NOPE"},
		{"GET missing name", []string{"ROLE", "GET"}, "ERR|usage:"},
		{"SET missing payload", []string{"ROLE", "SET"}, "ERR|usage:"},
		{"SET bad base64", []string{"ROLE", "SET", "%%%not-b64%%%"}, "ERR|bad base64:"},
		{"SET bad json", []string{"ROLE", "SET", base64.StdEncoding.EncodeToString([]byte("{bad"))}, "ERR|json decode:"},
		{"SET invalid name", []string{"ROLE", "SET", encodeB64JSON(t, Role{Name: "../bad"})}, "ERR|invalid role name"},
		{"BIND missing args", []string{"ROLE", "BIND", "r1"}, "ERR|usage:"},
		{"BIND bad base64", []string{"ROLE", "BIND", "r1", "%%%"}, "ERR|bad base64:"},
		{"BIND bad json", []string{"ROLE", "BIND", "r1", base64.StdEncoding.EncodeToString([]byte("{"))}, "ERR|json decode:"},
		{"BIND missing role", []string{"ROLE", "BIND", "ghost", encodeB64JSON(t, map[string]string{"session": "s1"})}, "ERR|role \"ghost\" not found"},
		{"PAUSE missing name", []string{"ROLE", "PAUSE"}, "ERR|usage:"},
		{"PAUSE missing role", []string{"ROLE", "PAUSE", "ghost"}, "ERR|role \"ghost\" not found"},
		{"RESUME missing name", []string{"ROLE", "RESUME"}, "ERR|usage:"},
		{"REMOVE missing name", []string{"ROLE", "REMOVE"}, "ERR|usage:"},
		{"REMOVE missing role", []string{"ROLE", "REMOVE", "ghost"}, "ERR|role \"ghost\" not found"},
		{"KNOCK missing name", []string{"ROLE", "KNOCK"}, "ERR|usage:"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := d.handleRole(tc.parts)
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("handleRole(%v) = %q, want substring %q", tc.parts, got, tc.wantSub)
			}
		})
	}
}

func TestHandleRoleAppliesTabLabelOnSetAndBind(t *testing.T) {
	d := newTestRoleDaemon(t)
	d.sessions["win-1"] = `\\.\pipe\fake-win-1`
	d.sessions["win-2"] = `\\.\pipe\fake-win-2`

	type call struct{ pipePath, tab, label string }
	var calls []call
	origSender := roleLabelSender
	roleLabelSender = func(pipePath, tab, label string) error {
		calls = append(calls, call{pipePath, tab, label})
		return nil
	}
	t.Cleanup(func() { roleLabelSender = origSender })

	// ROLE SET with Label pushes SET_TAB_LABEL.
	resp := d.handleRole([]string{"ROLE", "SET", encodeB64JSON(t, Role{
		Name:    "kiseizu",
		Label:   "規制図",
		Session: "win-1",
		Tab:     "0",
	})})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("SET failed: %q", resp)
	}
	if len(calls) != 1 || calls[0] != (call{`\\.\pipe\fake-win-1`, "0", "規制図"}) {
		t.Fatalf("unexpected SET label calls: %+v", calls)
	}

	// ROLE BIND to another session/tab pushes SET_TAB_LABEL to the new target.
	resp = d.handleRole([]string{"ROLE", "BIND", "kiseizu", encodeB64JSON(t, map[string]string{
		"session": "win-2",
		"tab":     "id=t_003",
	})})
	if !strings.HasPrefix(resp, "OK|") {
		t.Fatalf("BIND failed: %q", resp)
	}
	if len(calls) != 2 || calls[1] != (call{`\\.\pipe\fake-win-2`, "id=t_003", "規制図"}) {
		t.Fatalf("unexpected BIND label calls: %+v", calls)
	}
}
