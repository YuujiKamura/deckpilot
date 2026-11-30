package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIdleAuditDelayStartsWithObservedCompletion(t *testing.T) {
	a := idleAuditor{grace: 10 * time.Second}
	start := time.Now()
	finish := start.Add(-time.Minute)
	row := auditRow{At: start, Truth: "finished", EventAt: &finish, WindowState: "active"}
	history := a.compare(&row, auditHistory{})
	if row.Mismatch != "missed_completion" || !row.Incident {
		t.Fatalf("expected an initial missed completion, got %+v", row)
	}
	a.previous = start
	row = auditRow{At: start.Add(time.Second), Truth: "finished", EventAt: &finish, WindowState: "idle"}
	history = a.compare(&row, history)
	if row.Delay != nil {
		t.Fatal("completion predating the audit was counted as a delay")
	}

	a.previous = row.At
	finish = row.At.Add(500 * time.Millisecond)
	row = auditRow{At: start.Add(2 * time.Second), Truth: "finished", EventAt: &finish, WindowState: "active"}
	history = a.compare(&row, history)
	a.previous = row.At
	row = auditRow{At: start.Add(3 * time.Second), Truth: "finished", EventAt: &finish, WindowState: "idle"}
	history = a.compare(&row, history)
	if row.Delay == nil || *row.Delay != 1.5 {
		t.Fatalf("delay = %v, want 1.5 seconds", row.Delay)
	}
	a.previous = row.At
	row = auditRow{At: start.Add(4 * time.Second), Truth: "finished", EventAt: &finish, WindowState: "idle"}
	a.compare(&row, history)
	if row.Delay != nil {
		t.Fatal("counted the same completion twice")
	}
}

func TestIdleAuditDoesNotReadPartialLogRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout-example.jsonl")
	header := `{"timestamp":"2026-12-01T00:00:00Z","type":"session_meta","payload":{"cwd":"C:/example"}}` + "\n"
	start := `{"timestamp":"2026-12-01T00:00:01Z","type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	finish := `{"timestamp":"2026-12-01T00:00:30Z","type":"event_msg","payload":{"type":"task_complete"}}`
	if err := os.WriteFile(path, []byte(header+start+finish), 0o600); err != nil {
		t.Fatal(err)
	}
	log := auditLog{path: path, agent: "codex"}
	if err := log.read(false); err != nil {
		t.Fatal(err)
	}
	if log.state != "working" || log.evidence != 2 {
		t.Fatalf("read incomplete completion: %+v", log)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := log.read(false); err != nil {
		t.Fatal(err)
	}
	if log.state != "finished" || log.evidence != 3 {
		t.Fatalf("did not read appended completion: %+v", log)
	}
}

func TestIdleAuditRejectsTwoMatchingLogs(t *testing.T) {
	start := time.Now()
	meta := LaunchMeta{Agent: "codex -c model_reasoning_effort=low", Cwd: "C:/Example", LaunchedAt: start}
	first := &auditLog{agent: "codex", cwd: "c:/example", start: start.Add(time.Second)}
	other := &auditLog{agent: "codex", cwd: "c:/example", start: start.Add(2 * time.Second)}
	logs := map[string]*auditLog{"first": first}
	if got := auditMatch(meta, logs); got != first {
		t.Fatalf("got %v, want first log", got)
	}
	logs["other"] = other
	if auditMatch(meta, logs) != nil {
		t.Fatal("matched two candidate logs")
	}
}
