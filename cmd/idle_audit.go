package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YuujiKamura/deckpilot/daemon"
	"github.com/YuujiKamura/deckpilot/pipe"
)

type auditRow struct {
	At          time.Time  `json:"at"`
	Session     string     `json:"session,omitempty"`
	Tab         string     `json:"tab_id,omitempty"`
	Active      *bool      `json:"active"`
	Agent       string     `json:"agent,omitempty"`
	WindowState string     `json:"window_state,omitempty"`
	TabState    string     `json:"tab_state,omitempty"`
	Truth       string     `json:"truth,omitempty"`
	Log         string     `json:"log,omitempty"`
	LogLine     int        `json:"log_line,omitempty"`
	Event       string     `json:"event,omitempty"`
	EventAt     *time.Time `json:"event_at,omitempty"`
	CPU         *float64   `json:"cpu_percent"`
	AgentPID    uint32     `json:"agent_pid,omitempty"`
	Mismatch    string     `json:"mismatch,omitempty"`
	Incident    bool       `json:"incident,omitempty"`
	Screen      *string    `json:"screen,omitempty"`
	ScreenError string     `json:"screen_error,omitempty"`
	Delay       *float64   `json:"delay_seconds,omitempty"`
	Error       string     `json:"error,omitempty"`
}

type auditTab struct {
	row  auditRow
	meta LaunchMeta
	log  *auditLog
	pid  uint32
}

type auditHistory struct {
	mismatch     string
	finish       time.Time
	pendingDelay bool
}

type idleAuditor struct {
	logs     map[string]*auditLog
	history  map[string]auditHistory
	previous time.Time
	lastScan time.Time
	cpu      map[uint32]auditCPUPoint
	grace    time.Duration
}

func IdleAudit(args []string) error {
	flags := flag.NewFlagSet("idle-audit", flag.ContinueOnError)
	out := flags.String("out", filepath.Join(deckpilotHomeDir(), "idle-audit"), "audit directory")
	duration := flags.Duration("duration", 0, "stop after this duration (0 runs until interrupted)")
	grace := flags.Duration("grace", 10*time.Second, "completion grace period")
	summary := flags.Bool("summary", false, "summarize saved audit records")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *duration < 0 || *grace < 0 {
		return fmt.Errorf("idle-audit: unexpected arguments or negative duration")
	}
	if *summary {
		return printAuditSummary(*out, os.Stdout)
	}
	if err := os.MkdirAll(*out, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(*out, "audit-*.jsonl")
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintln(os.Stderr, f.Name())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return runIdleAudit(ctx, home, *grace, json.NewEncoder(f))
}

func runIdleAudit(ctx context.Context, home string, grace time.Duration, enc *json.Encoder) error {
	a := idleAuditor{
		logs: make(map[string]*auditLog), history: make(map[string]auditHistory),
		cpu: make(map[uint32]auditCPUPoint), grace: grace,
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		for _, row := range a.sample(home) {
			if err := enc.Encode(row); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (a *idleAuditor) sample(home string) []auditRow {
	raw, err := daemon.DaemonList()
	now := time.Now()
	var sessions []listEntry
	if err == nil {
		err = json.Unmarshal([]byte(raw), &sessions)
	}
	if err != nil {
		a.previous = time.Time{}
		return []auditRow{{At: now, Error: "デーモン無応答: " + err.Error()}}
	}
	tabs := readAuditTabs(sessions, now)
	if len(tabs) == 0 {
		return []auditRow{{At: now, Event: "no_sessions"}}
	}
	earliest := now
	for _, tab := range tabs {
		if !tab.meta.LaunchedAt.IsZero() && tab.meta.LaunchedAt.Before(earliest) {
			earliest = tab.meta.LaunchedAt
		}
	}
	if now.Sub(a.lastScan) >= time.Second && earliest.Before(now) {
		auditFindLogs(home, earliest, a.logs)
		a.lastScan = now
	}

	claims := make(map[*auditLog]int)
	pidClaims := make(map[uint32]int)
	for i := range tabs {
		tabs[i].log = auditMatch(tabs[i].meta, a.logs)
		claims[tabs[i].log]++
		pidClaims[tabs[i].pid]++
	}
	nextHistory := make(map[string]auditHistory)
	nextCPU := make(map[uint32]auditCPUPoint)
	rows := make([]auditRow, len(tabs))
	var screens sync.WaitGroup
	for i, tab := range tabs {
		row := tab.row
		if l := tab.log; l != nil && claims[l] == 1 && l.read(false) == nil && l.state != "" && !l.changed.After(now) {
			changed := l.changed
			row.Truth, row.Event, row.Log, row.LogLine, row.EventAt = l.state, l.kind, l.path, l.evidence, &changed
		}
		if tab.pid != 0 && pidClaims[tab.pid] == 1 {
			row.CPU = a.sampleCPU(tab.pid, nextCPU)
		} else {
			row.AgentPID = 0
		}
		key := row.Session + "/" + row.Tab
		if row.Log != "" {
			key = row.Session + "/" + row.Log
		}
		nextHistory[key] = a.compare(&row, a.history[key])
		rows[i] = row
		if row.Incident {
			screens.Add(1)
			go func(r *auditRow) {
				defer screens.Done()
				content, _, err := daemon.DaemonShowTab(r.Session, "buffer", "", "id="+r.Tab)
				if err != nil {
					r.ScreenError = err.Error()
				} else {
					r.Screen = &content
				}
			}(&rows[i])
		}
	}
	screens.Wait()
	a.previous, a.history, a.cpu = now, nextHistory, nextCPU
	return rows
}

func readAuditTabs(sessions []listEntry, now time.Time) []auditTab {
	results := make([][]auditTab, len(sessions))
	processes, _ := (daemon.SystemProcessLister{}).List()
	var reads sync.WaitGroup
	for i, session := range sessions {
		reads.Add(1)
		go func() {
			defer reads.Done()
			tabs := session.Tabs
			if len(tabs) == 0 && session.PipePath != "" {
				actual, _ := daemon.AuditTabs(session.PipePath)
				for _, tab := range actual {
					tabs = append(tabs, listTab{ID: tab.ID, Pwd: tab.Pwd, Active: tab.Active, State: tab.State})
				}
			}
			if len(tabs) == 0 {
				results[i] = []auditTab{{row: auditRow{At: now, Session: session.Name, WindowState: session.Status,
					Truth: "unmatched", Error: "tab inventory unavailable"}}}
				return
			}
			for _, t := range tabs {
				pid, agent := auditPaneAgent(session.PipePath, t.ID, processes)
				meta := auditReadMeta(session, t, len(tabs), pid, agent)
				row := auditRow{At: now, Session: session.Name, Tab: t.ID, Active: &t.Active,
					WindowState: session.Status, TabState: t.State, Agent: agent, AgentPID: pid, Truth: "unmatched"}
				if meta.Agent != "" {
					row.Agent = auditAgent(meta.Agent)
					if row.Agent == "" {
						row.Agent = meta.Agent
					}
				}
				if row.Agent != "" && auditAgent(row.Agent) == "" {
					row.Truth = "out_of_scope"
				}
				results[i] = append(results[i], auditTab{row: row, meta: meta, pid: pid})
			}
		}()
	}
	reads.Wait()
	var tabs []auditTab
	for _, group := range results {
		tabs = append(tabs, group...)
	}
	return tabs
}

func auditReadMeta(session listEntry, tab listTab, count int, pid uint32, agent string) LaunchMeta {
	var meta LaunchMeta
	raw, err := os.ReadFile(tabLaunchMetaPath(session.Name, tab.ID))
	if err == nil {
		if json.Unmarshal(raw, &meta) == nil && meta.SessionName == session.Name && meta.TabID == tab.ID {
			return meta
		}
		return LaunchMeta{}
	}
	if errors.Is(err, os.ErrNotExist) {
		meta, ok, _ := ReadLaunchMeta(session.Name)
		if ok && ((count == 1 && auditSameCwd(meta.Cwd, tab.Pwd)) ||
			(auditAgent(meta.Agent) != "" && auditAgent(meta.Agent) == agent && auditProcessStartedNear(pid, meta.LaunchedAt))) {
			return meta
		}
	}
	return LaunchMeta{}
}

func auditPaneAgent(path, tab string, processes []daemon.ProcessInfo) (uint32, string) {
	target := "id=" + tab
	if path == "" || !pipe.ValidTab(target) {
		return 0, ""
	}
	raw, err := pipe.SendRecv(path, "PANE_PID|"+target)
	fields := strings.Split(strings.TrimSpace(raw), "|")
	if err != nil || len(fields) != 3 || fields[0] != "PANE_PID" {
		return 0, ""
	}
	root, err := strconv.ParseUint(fields[2], 10, 32)
	if err != nil || root == 0 {
		return 0, ""
	}
	return auditAgentPID(processes, uint32(root))
}

func auditAgentPID(processes []daemon.ProcessInfo, root uint32) (uint32, string) {
	descendants := map[uint32]bool{root: true}
	for {
		before := len(descendants)
		for _, p := range processes {
			if descendants[p.PPID] {
				descendants[p.PID] = true
			}
		}
		if len(descendants) == before {
			break
		}
	}
	var pid uint32
	var agent string
	for _, p := range processes {
		name := strings.TrimSuffix(strings.ToLower(p.Name), ".exe")
		if !descendants[p.PID] {
			continue
		}
		switch name {
		case "codex-x86_64-pc-windows-msvc":
			name = "codex"
		case "antigravity":
			name = "agy"
		case "codex", "claude", "agy", "gemini":
		default:
			continue
		}
		if pid != 0 {
			return 0, ""
		}
		pid, agent = p.PID, name
	}
	return pid, agent
}

func (a *idleAuditor) compare(row *auditRow, previous auditHistory) auditHistory {
	// Window status is the signal under test even for background tabs.
	// The tab state is retained separately because "open" has no idle verdict.
	idle := row.WindowState == "idle"
	finish := row.Truth == "finished" && row.EventAt != nil
	switch {
	case row.Truth == "working" && (idle || row.WindowState == "stalled"):
		row.Mismatch = "false_idle"
	case finish && !idle && row.At.Sub(*row.EventAt) >= a.grace:
		row.Mismatch = "missed_completion"
	}
	row.Incident = row.Mismatch != "" && row.Mismatch != previous.mismatch
	next := auditHistory{mismatch: row.Mismatch}
	if finish && !row.EventAt.After(row.At) {
		next.finish = *row.EventAt
		switch {
		case a.previous.IsZero():
			// Finishes that predate coverage do not have a measured delay.
		case previous.finish.Equal(next.finish):
			next.pendingDelay = previous.pendingDelay
		default:
			next.pendingDelay = !next.finish.Before(a.previous)
		}
		if idle && next.pendingDelay {
			delay := row.At.Sub(next.finish).Seconds()
			row.Delay, next.pendingDelay = &delay, false
		}
	}
	return next
}
