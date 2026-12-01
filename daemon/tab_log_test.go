package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSendRequiresTabInMultiTabWindow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		single  bool
		command []string
		wantTab int
	}{
		{"implicit multiple", false, []string{"SEND", "test", ""}, -1},
		{"implicit single", true, []string{"SEND", "test", ""}, 0},
		{"explicit multiple", false, []string{"SENDTAB", "test", "", "", "0"}, 0},
		{"raw multiple", false, []string{"SENDRAW", "test", "DQ=="}, -1},
		{"raw single", true, []string{"SENDRAW", "test", "DQ=="}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			win := newTypingWindow(t, true)
			if tc.single {
				win.mu.Lock()
				win.single, win.active = true, 0
				win.mu.Unlock()
			}
			d := &Daemon{sessions: map[string]string{"test": win.path}}
			var reply string
			switch tc.command[0] {
			case "SEND":
				reply = d.handleSend(tc.command)
			case "SENDTAB":
				reply = d.handleSendTab(tc.command)
			case "SENDRAW":
				reply = d.handleSendRaw(tc.command)
			}
			got := win.delivered()
			if tc.wantTab < 0 {
				if !strings.HasPrefix(reply, "ERR|") || !strings.Contains(reply, "deckpilot show test --tabs") || len(got[0])+len(got[1]) != 0 {
					t.Fatalf("reply = %q, writes = %q", reply, got)
				}
			} else if !strings.HasPrefix(reply, "OK|") || len(got[tc.wantTab]) != 1 || got[tc.wantTab][0] != "\r" || len(got[1-tc.wantTab]) != 0 {
				t.Fatalf("reply = %q, writes = %q", reply, got)
			}
		})
	}
}

func TestTabListLogChangesBySession(t *testing.T) {
	var out bytes.Buffer
	d := &Daemon{tabLog: &tabListLog{out: &out, previous: make(map[string]map[string]struct{})}}
	for _, tc := range []struct {
		session, raw string
		changed      bool
		active       int
	}{
		{"a", "LIST_TABS|1|0\nTAB|0|t_001|pwd=C:\\a|pid=42", false, 0},
		{"b", "LIST_TABS|0|0", false, 0},
		{"a", "LIST_TABS|2|0\nTAB|0|t_001|pid=42\nTAB|1|t_002|pid=43", true, 0},
		{"a", "LIST_TABS|2|1\nTAB|1|t_001|pid=42\nTAB|0|t_002|pid=43", false, 1},
		{"a", "LIST_TABS|2|0\nTAB|0|t_003|pid=42\nTAB|1|t_004|pid=43", true, 0},
		{"a", "LIST_TABS|1|0\nTAB|0|t_003|pid=42", true, 0},
		{"a", "LIST_TABS|0|0", true, 0},
	} {
		d.recordTabList(tc.session, "", tc.raw, nil)
		line, err := out.ReadBytes('\n')
		if err != nil || out.Len() != 0 {
			t.Fatalf("expected exactly one JSONL row, got %q (err %v)", line, err)
		}
		var got tabListRecord
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatal(err)
		}
		if got.Session != tc.session || got.Time.IsZero() || got.TabsChanged != tc.changed || got.ActiveIndex == nil || *got.ActiveIndex != tc.active {
			t.Fatalf("unexpected record: %s", line)
		}
		if strings.Contains(tc.raw, "pwd=") && (got.Tabs[0].Pwd != "C:\\a" || got.Tabs[0].PID != 42) {
			t.Fatalf("unexpected tab fields: %s", line)
		}
	}
}
