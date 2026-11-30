package cmd

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type auditEvent struct {
	Type      string    `json:"type"`
	Cwd       string    `json:"cwd"`
	At        time.Time `json:"timestamp"`
	Meta      bool      `json:"isMeta"`
	Sidechain bool      `json:"isSidechain"`
	Payload   struct {
		Type string    `json:"type"`
		Cwd  string    `json:"cwd"`
		At   time.Time `json:"timestamp"`
	} `json:"payload"`
	Message struct {
		Stop string `json:"stop_reason"`
	} `json:"message"`
}

type auditLog struct {
	path, agent, cwd, state, kind string
	start, changed                time.Time
	offset                        int64
	line, evidence                int
}

func (l *auditLog) read(headerOnly bool) error {
	f, err := os.Open(l.path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(l.offset, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReader(f)
	for {
		raw, err := r.ReadBytes('\n')
		if err == io.EOF {
			return nil // The writer may still be appending this record.
		}
		if err != nil {
			return err
		}
		var e auditEvent
		l.offset += int64(len(raw))
		l.line++
		if json.Unmarshal(raw, &e) != nil || e.Sidechain {
			continue
		}
		if l.start.IsZero() {
			switch {
			case l.agent == "codex" && e.Type == "session_meta":
				l.start, l.cwd = e.Payload.At, e.Payload.Cwd
				if l.start.IsZero() {
					l.start = e.At
				}
			case l.agent == "claude" && e.Type == "user" && !e.Meta:
				l.start, l.cwd = e.At, e.Cwd
			}
		}
		l.observe(e)
		if headerOnly && !l.start.IsZero() {
			return nil
		}
	}
}

func (l *auditLog) observe(e auditEvent) {
	if e.At.IsZero() {
		return
	}
	state, kind := "", ""
	if l.agent == "codex" && e.Type == "event_msg" {
		// The interactive approval fixture persisted the shell call but no
		// pending/decision event. A shell call alone does not identify a wait.
		kind = e.Payload.Type
		switch kind {
		case "task_started":
			state = "working"
		case "task_complete":
			state = "finished"
		}
	}
	if l.agent == "claude" {
		switch {
		case e.Type == "user" && !e.Meta:
			state, kind = "working", "user"
		case e.Type == "assistant" && e.Message.Stop == "tool_use":
			state, kind = "working", "tool_use"
		case e.Type == "assistant" && e.Message.Stop == "end_turn":
			state, kind = "finished", "end_turn"
		}
	}
	if state != "" {
		// Claude can emit several blocks with the same end_turn verdict.
		if state != "finished" || l.state != state || l.agent == "codex" {
			l.state, l.kind, l.changed, l.evidence = state, kind, e.At, l.line
		}
	}
}

const auditLaunchWindow = 2 * time.Minute

func auditAgent(agent string) string {
	fields := strings.Fields(strings.ToLower(agent))
	if len(fields) == 0 {
		return ""
	}
	switch strings.TrimSuffix(filepath.Base(fields[0]), ".exe") {
	case "claude", "sonnet", "haiku", "opus":
		return "claude"
	case "codex":
		return "codex"
	default:
		return ""
	}
}

func auditSameCwd(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func auditFindLogs(home string, earliest time.Time, logs map[string]*auditLog) {
	roots := map[string]string{
		"codex":  filepath.Join(home, ".codex", "sessions"),
		"claude": filepath.Join(home, ".claude", "projects"),
	}
	if codexHome := os.Getenv("CODEX_HOME"); codexHome != "" {
		roots["codex"] = filepath.Join(codexHome, "sessions")
	}
	for agent, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".jsonl" {
				return nil
			}
			if agent == "codex" && !strings.HasPrefix(d.Name(), "rollout-") {
				return nil
			}
			if agent == "claude" && filepath.Dir(filepath.Dir(path)) != root {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.ModTime().Before(earliest) || logs[path] != nil {
				return nil
			}
			l := &auditLog{path: path, agent: agent}
			if l.read(true) == nil && !l.start.IsZero() {
				logs[path] = l
			}
			return nil
		})
	}
}

func auditMatch(meta LaunchMeta, logs map[string]*auditLog) *auditLog {
	var match *auditLog
	for _, l := range logs {
		if l.agent != auditAgent(meta.Agent) || !auditSameCwd(l.cwd, meta.Cwd) {
			continue
		}
		delta := l.start.Sub(meta.LaunchedAt)
		if delta < 0 || delta > auditLaunchWindow {
			continue
		}
		if match != nil {
			return nil
		}
		match = l
	}
	return match
}
