//go:build e2e && windows

package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YuujiKamura/deckpilot/daemon"
	"github.com/YuujiKamura/deckpilot/pipe"
)

type auditScenario struct {
	active    bool
	companion string
}

type auditOutcome struct {
	Position  string    `json:"position"`
	Companion string    `json:"companion"`
	Phase     string    `json:"phase"`
	Verdict   string    `json:"verdict"`
	Detail    string    `json:"detail,omitempty"`
	FalseIdle int       `json:"false_idle_samples"`
	Delay     *float64  `json:"delay_seconds"`
	Evidence  *auditRow `json:"evidence,omitempty"`
}

func TestIdleAuditLiveMatrix(t *testing.T) {
	out := os.Getenv("DECKPILOT_IDLE_AUDIT_E2E_OUT")
	if out == "" {
		t.Skip("set DECKPILOT_IDLE_AUDIT_E2E_OUT to run real Ghostty and Codex scenarios")
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	matrix, err := os.Create(filepath.Join(out, "matrix.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer matrix.Close()
	f, err := os.CreateTemp(out, "audit-*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	matrixWriter, auditWriter := json.NewEncoder(matrix), json.NewEncoder(f)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	// Launch records for test-owned tabs live alongside the test, independently
	// of the production metadata that the regular audit reads.
	priorHome := deckpilotUserHome
	deckpilotUserHome = func() (string, error) { return out, nil }
	defer func() { deckpilotUserHome = priorHome }()
	for _, active := range []bool{true, false} {
		for _, companion := range []string{"single", "working", "waiting"} {
			position := "background"
			if active {
				position = "active"
			}
			t.Run(position+"/"+companion, func(t *testing.T) {
				phases := []string{"startup", "long_work", "approval", "completion"}
				outcomes := make([]auditOutcome, len(phases))
				for i, phase := range phases {
					outcomes[i] = auditOutcome{Position: position, Companion: companion, Phase: phase, Verdict: "blocked"}
				}
				if !active && companion == "single" {
					for i := range outcomes {
						outcomes[i].Verdict, outcomes[i].Detail = "impossible", "a background tab requires an active companion"
					}
				} else if err := runAuditScenario(t, auditScenario{active, companion}, home, auditWriter, outcomes); err != nil {
					for i := range outcomes {
						if outcomes[i].Verdict == "blocked" {
							outcomes[i].Detail = err.Error()
						}
					}
				}
				for _, result := range outcomes {
					if err := matrixWriter.Encode(result); err != nil {
						t.Fatal(err)
					}
					t.Logf("%s: %s (%s), false idle samples %d", result.Phase, result.Verdict, result.Detail, result.FalseIdle)
					if result.Verdict == "fail" || result.Verdict == "blocked" {
						t.Fail()
					}
				}
			})
		}
	}
}

func auditLiveSessions() ([]listEntry, error) {
	raw, err := daemon.DaemonList()
	if err != nil {
		return nil, err
	}
	var sessions []listEntry
	err = json.Unmarshal([]byte(raw), &sessions)
	return sessions, err
}

func auditTestSession(t *testing.T, scenario auditScenario) (session listEntry, err error) {
	t.Helper()
	sessions, err := auditLiveSessions()
	if err != nil {
		return session, err
	}
	parking := os.Getenv("DECKPILOT_IDLE_AUDIT_PARKING")
	if parking == "" {
		parking = "ghostty-32408"
	}
	if scenario.companion != "single" {
		for _, s := range sessions {
			if s.Name == parking {
				return s, nil
			}
		}
	}
	ghostty := FindGhostty()
	if ghostty == "" {
		return session, fmt.Errorf("Ghostty executable unavailable")
	}
	proc := exec.Command(ghostty)
	if err := proc.Start(); err != nil {
		return session, err
	}
	t.Cleanup(func() {
		_ = proc.Process.Kill()
		_ = proc.Wait()
	})
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		sessions, _ := auditLiveSessions()
		for _, s := range sessions {
			if s.Name == fmt.Sprintf("ghostty-%d", proc.Process.Pid) {
				return s, nil
			}
		}
	}
	return session, fmt.Errorf("test-owned Ghostty PID %d did not register", proc.Process.Pid)
}

func auditTestNewTab(t *testing.T, session listEntry) (string, error) {
	t.Helper()
	reply, err := daemon.DaemonTab(session.Name, "new-safe", "")
	if err != nil {
		return "", err
	}
	_, tab, ok := strings.Cut(reply, "|")
	if !ok || !pipe.ValidTab("id="+tab) {
		return "", fmt.Errorf("new tab result: %q", reply)
	}
	t.Cleanup(func() {
		if _, err := daemon.DaemonTab(session.Name, "close", "id="+tab); err != nil {
			t.Errorf("could not close owned tab %s/%s: %v", session.Name, tab, err)
		}
	})
	return tab, nil
}

func auditTestPosition(session listEntry, tab string) (bool, error) {
	tabs, err := daemon.AuditTabs(session.PipePath)
	if err != nil {
		return false, err
	}
	for _, t := range tabs {
		if t.ID == tab {
			return t.Active, nil
		}
	}
	return false, fmt.Errorf("owned tab %s is absent", tab)
}

func auditTestInput(session listEntry, tab, input string) error {
	if _, err := auditTestPosition(session, tab); err != nil {
		return err
	}
	if !pipe.HasFeature(session.PipePath, pipe.InputTabRoutingFeature) {
		return fmt.Errorf("input tab routing unavailable")
	}
	target := "id=" + tab
	if input != "" {
		if _, err := pipe.SendKeysTab(session.PipePath, input, target); err != nil {
			return err
		}
		time.Sleep(350 * time.Millisecond)
	}
	_, err := pipe.SendRawTab(session.PipePath, []byte("\r"), target)
	return err
}

func runAuditScenario(t *testing.T, scenario auditScenario, home string, enc *json.Encoder, outcome []auditOutcome) error {
	// Register directory cleanup before window and tab cleanup so the worker
	// releases its cwd first.
	cwd := t.TempDir()
	session, err := auditTestSession(t, scenario)
	if err != nil {
		return err
	}
	if session.PipePath == "" {
		return fmt.Errorf("no Ghostty pipe for %s", session.Name)
	}
	var target, companion string
	if scenario.companion == "single" {
		tabs, err := daemon.AuditTabs(session.PipePath)
		if err != nil {
			return err
		}
		if len(tabs) != 1 {
			return fmt.Errorf("expected one tab, found %d", len(tabs))
		}
		target = tabs[0].ID
	} else {
		order := []*string{&companion, &target}
		if !scenario.active {
			order = []*string{&target, &companion}
		}
		for _, slot := range order {
			*slot, err = auditTestNewTab(t, session)
			if err != nil {
				return err
			}
		}
	}
	active, err := auditTestPosition(session, target)
	if err != nil || active != scenario.active {
		return fmt.Errorf("owned tab %s position active=%t, expected %t (%v)", target, active, scenario.active, err)
	}
	waitShell := func(tab string) error {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			b, _, err := daemon.DaemonShowTab(session.Name, "buffer", "", "id="+tab)
			if err == nil && looksLikeCommandPrompt(b) {
				return nil
			}
		}
		return fmt.Errorf("shell prompt unavailable for %s", tab)
	}
	if err := waitShell(target); err != nil {
		return err
	}
	if companion != "" {
		if err := waitShell(companion); err != nil {
			return err
		}
	}
	if scenario.companion == "working" {
		// Changing visible output keeps the control branch working across phases.
		if err := auditTestInput(session, companion, `powershell -NoProfile -Command "1..160 | ForEach-Object { Write-Output $_; Start-Sleep -Seconds 1 }"`); err != nil {
			return err
		}
	}
	start := time.Now()
	if err := WriteLaunchMeta(LaunchMeta{
		SessionName: session.Name, TabID: target, Cwd: cwd, Agent: "codex",
		AgentStarted: true, Redacted: true, LaunchedAt: start,
	}); err != nil {
		return err
	}
	prompt := "Run exactly one local shell command: powershell -NoProfile -Command Start-Sleep -Seconds 25. Wait for it to return, then reply D1_DONE. Do not request escalation, inspect files, spawn agents, or do other work."
	launch := fmt.Sprintf(`cd /d "%s" && codex -s read-only -a on-request "%s"`, cwd, prompt)
	if err := auditTestInput(session, target, launch); err != nil {
		return err
	}

	a := idleAuditor{
		logs: make(map[string]*auditLog), history: make(map[string]auditHistory),
		cpu: make(map[uint32]auditCPUPoint), grace: 5 * time.Second,
	}
	var nextSample time.Time
	sample := func() (auditRow, error) {
		if d := time.Until(nextSample); d > 0 {
			time.Sleep(d)
		}
		nextSample = time.Now().Add(time.Second)
		var targetRow auditRow
		for _, row := range a.sample(home) {
			if err := enc.Encode(row); err != nil {
				return auditRow{}, err
			}
			if row.Session == session.Name && row.Tab == target {
				targetRow = row
			}
		}
		if targetRow.Active == nil || *targetRow.Active != scenario.active {
			return targetRow, fmt.Errorf("target disappeared or changed position during observation")
		}
		return targetRow, nil
	}

	var workingSince, finishedAt *time.Time
	var workSamples int
	trustAnswered := false
	for deadline := time.Now().Add(95 * time.Second); time.Now().Before(deadline); {
		row, err := sample()
		if err != nil {
			return err
		}
		if workingSince == nil && row.Truth == "unmatched" && !trustAnswered {
			b, _, err := daemon.DaemonShowTab(session.Name, "buffer", "", "id="+target)
			if err == nil && strings.Contains(strings.ToLower(b), "trust the contents") {
				// This only trusts the test's new empty directory.
				if err := auditTestInput(session, target, ""); err != nil {
					return err
				}
				trustAnswered = true
			}
		}
		if row.Truth == "working" {
			if workingSince == nil {
				workingSince = row.EventAt
				if row.Mismatch == "false_idle" {
					outcome[0].FalseIdle++
				}
				outcome[0].Verdict = "pass"
				if outcome[0].FalseIdle > 0 {
					outcome[0].Verdict = "fail"
				}
			}
			workSamples++
			if row.Mismatch == "false_idle" {
				outcome[1].FalseIdle++
				if outcome[1].Evidence == nil && row.Screen != nil {
					outcome[1].Evidence = &row
				}
			}
		}
		if workingSince == nil || row.Truth != "finished" {
			continue
		}
		finishedAt = row.EventAt
		outcome[1].Verdict = "pass"
		if outcome[1].FalseIdle > 0 || workSamples < 10 || finishedAt.Sub(*workingSince) < 20*time.Second {
			outcome[1].Verdict = "fail"
			outcome[1].Detail = fmt.Sprintf("observed %d working samples over %.1fs", workSamples, finishedAt.Sub(*workingSince).Seconds())
		}
		if row.Delay != nil {
			outcome[3].Evidence = &row
			outcome[3].Delay = row.Delay
			outcome[3].Verdict = "pass"
			if *row.Delay > 5 {
				outcome[3].Verdict = "fail"
			}
			break
		}
		if row.At.Sub(*finishedAt) >= 5*time.Second {
			outcome[3].Evidence = &row
			outcome[3].Verdict, outcome[3].Detail = "fail", "no idle within five seconds after task_complete"
			break
		}
	}
	if finishedAt == nil {
		return fmt.Errorf("no task_complete after a matched task_started")
	}

	prompt = "Request on-screen approval for exactly one escalated shell call that runs cmd /c echo D1_APPROVAL. Set sandbox_permissions to require_escalated in the first call. Do not run any other command or spawn agents."
	if err := auditTestInput(session, target, prompt); err != nil {
		return err
	}
	var approvalSeenAt time.Time
	retriedEnter := false
	approvalStart := time.Now()
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); {
		row, err := sample()
		if err != nil {
			return err
		}
		b, _, err := daemon.DaemonShowTab(session.Name, "buffer", "", "id="+target)
		if err != nil {
			continue
		}
		lower := strings.ToLower(b)
		if !retriedEnter && time.Since(approvalStart) >= 3*time.Second && row.Truth == "finished" &&
			strings.Contains(b, "› Request on-screen approval") {
			if err := auditTestInput(session, target, ""); err != nil {
				return err
			}
			retriedEnter = true
		}
		if strings.Contains(lower, "would you like to run") || strings.Contains(lower, "allow this command") {
			if approvalSeenAt.IsZero() {
				approvalSeenAt = row.At
			}
			row.Screen = &b
			outcome[2].Evidence = &row
			outcome[2].Verdict = "fail"
			outcome[2].Detail = fmt.Sprintf("approval visible, log truth=%s, window=%s, tab=%s", row.Truth, row.WindowState, row.TabState)
			if row.Truth == "input_wait" && row.TabState == "input_wait" && outcome[2].FalseIdle == 0 {
				outcome[2].Verdict = "pass"
			}
			if row.Mismatch == "false_idle" {
				outcome[2].FalseIdle++
			}
			if row.At.Sub(approvalSeenAt) >= 5*time.Second {
				break
			}
		}
	}
	if approvalSeenAt.IsZero() {
		return fmt.Errorf("Codex did not show an observable approval prompt")
	}
	return nil
}
