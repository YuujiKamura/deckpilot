package daemon

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	defaultKnockPrompt     = "Periodic knock: check pending tasks and proceed."
	defaultGateTimeoutSec  = 15
	maxGateOutputRunes     = 200
	knockLoopTickInterval  = 5 * time.Second
)

// KnockOutcome is the result of evaluating and optionally knocking a role.
type KnockOutcome struct {
	Role        string `json:"role"`
	Status      string `json:"status"`
	GateStatus  string `json:"gate_status,omitempty"`
	GateOutput  string `json:"gate_output,omitempty"`
	RecycleHint bool   `json:"recycle_hint,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// KnockDeps injects clock, session state, gate execution, and knock delivery
// so EvaluateAndKnock can be unit-tested without real processes or pipes.
type KnockDeps struct {
	Now          func() time.Time
	SessionState func(session string) (status string, exists bool)
	RunGate      func(ctx context.Context, workDir, cmd string) (exitCode int, output string, err error)
	SendKnock    func(session, tab, prompt string) error
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func defaultRunGate(ctx context.Context, workDir, cmd string) (int, string, error) {
	var c *exec.Cmd
	if runtime.GOOS == "windows" {
		c = exec.CommandContext(ctx, "cmd.exe", "/C", cmd)
	} else {
		c = exec.CommandContext(ctx, "sh", "-c", cmd)
	}
	if workDir != "" {
		c.Dir = workDir
	}
	raw, err := c.CombinedOutput()
	out := truncateRunes(strings.TrimSpace(string(raw)), maxGateOutputRunes)
	if err == nil {
		return 0, out, nil
	}
	if ctx.Err() != nil {
		return -1, out, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), out, nil
	}
	return -1, out, err
}

func formatKnockPrompt(prompt, gateOutput string) string {
	if prompt == "" {
		prompt = defaultKnockPrompt
	}
	if gateOutput != "" {
		if strings.Contains(prompt, "{{gate_output}}") {
			return strings.ReplaceAll(prompt, "{{gate_output}}", gateOutput)
		}
		return prompt + "\n[gate]\n" + gateOutput
	}
	return strings.TrimSpace(strings.ReplaceAll(prompt, "{{gate_output}}", ""))
}

// EvaluateAndKnock evaluates whether a role is due and eligible for a knock,
// runs its optional gate command, sends the knock prompt, and records state.
func EvaluateAndKnock(store *RoleStore, deps KnockDeps, name string, force bool) KnockOutcome {
	if store == nil {
		return KnockOutcome{Role: name, Status: "not_found"}
	}
	role, ok := store.Get(name)
	if !ok {
		return KnockOutcome{Role: name, Status: "not_found"}
	}

	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	if !force {
		if !role.Enabled {
			return KnockOutcome{Role: name, Status: "skipped_disabled"}
		}
		if role.IntervalSec <= 0 {
			return KnockOutcome{
				Role:   name,
				Status: "skipped_interval",
				Detail: "manual-only (interval_sec=0)",
			}
		}
		lastAttempt := role.LastKnockAt
		if role.LastGateAt.After(lastAttempt) {
			lastAttempt = role.LastGateAt
		}
		if !lastAttempt.IsZero() && now.Sub(lastAttempt) < time.Duration(role.IntervalSec)*time.Second {
			return KnockOutcome{Role: name, Status: "skipped_interval"}
		}
	}

	if role.Session == "" {
		_, _ = store.RecordKnockResult(name, func(r *Role) {
			r.LastKnockStatus = "skipped_unbound"
		})
		return KnockOutcome{Role: name, Status: "skipped_unbound"}
	}

	var status string
	var exists bool
	if deps.SessionState != nil {
		status, exists = deps.SessionState(role.Session)
	}
	if !exists || status == "dead" {
		_, _ = store.RecordKnockResult(name, func(r *Role) {
			r.LastKnockStatus = "skipped_dead"
		})
		return KnockOutcome{Role: name, Status: "skipped_dead"}
	}
	if !force && status != "idle" {
		_, _ = store.RecordKnockResult(name, func(r *Role) {
			r.LastKnockStatus = "skipped_busy"
		})
		return KnockOutcome{
			Role:   name,
			Status: "skipped_busy",
			Detail: "session status=" + status,
		}
	}

	if !force && role.MaxKnocks > 0 && role.KnockCount >= role.MaxKnocks {
		_, _ = store.RecordKnockResult(name, func(r *Role) {
			r.LastKnockStatus = "recycle_needed"
		})
		return KnockOutcome{
			Role:        name,
			Status:      "recycle_needed",
			RecycleHint: true,
			Detail:      fmt.Sprintf("reached max_knocks=%d; recycle session", role.MaxKnocks),
		}
	}

	var gateStatus string
	var gateOut string
	var gateRan bool

	if role.GateCmd != "" {
		if force {
			gateStatus = "bypassed"
		} else {
			runGate := deps.RunGate
			if runGate == nil {
				runGate = defaultRunGate
			}
			timeoutSec := role.GateTimeoutSec
			if timeoutSec <= 0 {
				timeoutSec = defaultGateTimeoutSec
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
			exitCode, out, err := runGate(ctx, role.WorkDir, role.GateCmd)
			cancel()

			gateRan = true
			gateOut = truncateRunes(strings.TrimSpace(out), maxGateOutputRunes)
			if err != nil || exitCode != 0 {
				gs := "skip"
				if err != nil && exitCode == -1 {
					gs = "error"
				}
				_, _ = store.RecordKnockResult(name, func(r *Role) {
					r.LastGateAt = now
					r.LastGateStatus = gs
					r.LastGateOutput = gateOut
					r.LastKnockStatus = "skipped_gate"
				})
				detail := ""
				if err != nil {
					detail = err.Error()
				}
				return KnockOutcome{
					Role:       name,
					Status:     "skipped_gate",
					GateStatus: gs,
					GateOutput: gateOut,
					Detail:     detail,
				}
			}
			gateStatus = "pass"
		}
	}

	if deps.SendKnock == nil {
		err := errors.New("send knock not configured")
		_, _ = store.RecordKnockResult(name, func(r *Role) {
			r.LastKnockStatus = "error"
		})
		return KnockOutcome{
			Role:       name,
			Status:     "error",
			GateStatus: gateStatus,
			GateOutput: gateOut,
			Detail:     err.Error(),
		}
	}

	prompt := formatKnockPrompt(role.KnockPrompt, gateOut)
	if strings.TrimSpace(role.ReportTo) != "" {
		prompt += fmt.Sprintf("\n[report_to: %s] 完了・停止時は `deckpilot role report %s \"<1行要約>\"` で報告してください。", role.ReportTo, role.Name)
	}
	if err := deps.SendKnock(role.Session, role.Tab, prompt); err != nil {
		_, _ = store.RecordKnockResult(name, func(r *Role) {
			r.LastKnockStatus = "error"
		})
		return KnockOutcome{
			Role:       name,
			Status:     "error",
			GateStatus: gateStatus,
			GateOutput: gateOut,
			Detail:     err.Error(),
		}
	}

	updated, _ := store.RecordKnockResult(name, func(r *Role) {
		r.KnockCount++
		r.LastKnockAt = now
		if gateRan {
			r.LastGateAt = now
		}
		r.LastGateStatus = gateStatus
		r.LastGateOutput = gateOut
		r.LastKnockStatus = "sent"
	})

	recycleHint := role.MaxKnocks > 0 && updated.KnockCount >= role.MaxKnocks
	return KnockOutcome{
		Role:        name,
		Status:      "sent",
		GateStatus:  gateStatus,
		GateOutput:  gateOut,
		RecycleHint: recycleHint,
	}
}

// KnockRole evaluates and knocks the named role using live daemon state.
func (d *Daemon) KnockRole(name string, force bool) KnockOutcome {
	deps := KnockDeps{
		Now: time.Now,
		SessionState: func(session string) (string, bool) {
			d.mu.Lock()
			w, ok := d.watchers[session]
			d.mu.Unlock()
			if !ok || w == nil {
				return "", false
			}
			return w.Status(), true
		},
		RunGate:   defaultRunGate,
		SendKnock: d.sendKnockToTarget,
	}
	return EvaluateAndKnock(d.roles, deps, name, force)
}

func (d *Daemon) sendKnockToTarget(session, tab, prompt string) error {
	msgB64 := base64.StdEncoding.EncodeToString([]byte(prompt))
	var resp string
	if tab != "" {
		resp = d.handleSendTab([]string{"SENDTAB", session, msgB64, "knock", tab})
	} else {
		resp = d.handleSend([]string{"SEND", session, msgB64, "knock"})
	}
	resp = strings.TrimSpace(resp)
	if strings.HasPrefix(resp, "ERR|") {
		return errors.New(strings.TrimPrefix(resp, "ERR|"))
	}
	if !strings.HasPrefix(resp, "OK|") {
		return fmt.Errorf("unexpected send response: %s", resp)
	}
	return nil
}

// knockLoop periodically evaluates enabled roles with IntervalSec > 0.
func (d *Daemon) knockLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(knockLoopTickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if d.roles == nil {
				continue
			}
			for _, r := range d.roles.List() {
				if !r.Enabled || r.IntervalSec <= 0 {
					continue
				}
				outcome := d.KnockRole(r.Name, false)
				switch outcome.Status {
				case "sent", "recycle_needed", "error":
					log.Printf("daemon: knock role=%s status=%s detail=%q", r.Name, outcome.Status, outcome.Detail)
				}
			}
		}
	}
}
