package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YuujiKamura/deckpilot/pipe"
)

type loggedTab struct {
	Index int    `json:"index"`
	ID    string `json:"id"`
	Pwd   string `json:"pwd"`
	PID   int    `json:"pid,omitempty"`
}

type tabListRecord struct {
	Time        time.Time   `json:"time"`
	Session     string      `json:"session"`
	ActiveIndex *int        `json:"active_index"`
	Tabs        []loggedTab `json:"tabs"`
	TabsChanged bool        `json:"tabs_changed,omitempty"`
	Error       string      `json:"error,omitempty"`
}

type tabListLog struct {
	mu       sync.Mutex
	out      io.Writer
	previous map[string]map[string]struct{}
}

func (l *tabListLog) append(record tabListRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := make(map[string]struct{}, len(record.Tabs))
	if record.Error == "" {
		for _, tab := range record.Tabs {
			ids[tab.ID] = struct{}{}
		}
		previous, seen := l.previous[record.Session]
		record.TabsChanged = seen && !maps.Equal(previous, ids)
	}
	if err := json.NewEncoder(l.out).Encode(record); err != nil {
		return err
	}
	if record.Error == "" {
		l.previous[record.Session] = ids
	}
	return nil
}

func (d *Daemon) listTabs(name, path string) (string, error) {
	raw, err := pipe.ListTabs(path)
	d.recordTabList(name, path, raw, err)
	return raw, err
}

type loggedTabReader struct {
	tabReader
	d          *Daemon
	name, path string
}

func (r loggedTabReader) ListTabs() (string, error) {
	raw, err := r.tabReader.ListTabs()
	r.d.recordTabList(r.name, r.path, raw, err)
	return raw, err
}

func (d *Daemon) recordTabList(name, path, raw string, readErr error) {
	if d.tabLog == nil {
		return
	}
	record := tabListRecord{Time: time.Now().UTC(), Session: name, Tabs: []loggedTab{}}
	if readErr != nil {
		record.Error = sanitizeErr(readErr)
	} else {
		header, _, _ := strings.Cut(raw, "\n")
		fields := strings.Split(strings.TrimSpace(header), "|")
		tabs := parseTabList(raw)
		if len(fields) >= 3 {
			if active, err := strconv.Atoi(fields[2]); err == nil {
				record.ActiveIndex = &active
			}
			if count, err := strconv.Atoi(fields[1]); err != nil || count != len(tabs) {
				record.Error = "incomplete or invalid tab list"
			}
		} else {
			record.Error = "invalid tab list header"
		}
		for _, tab := range tabs {
			pid := tab.PID
			if pid <= 0 && record.Error == "" {
				pid = panePID(path, tab.Index)
			}
			record.Tabs = append(record.Tabs, loggedTab{Index: tab.Index, ID: tab.ID, Pwd: tab.Pwd, PID: pid})
		}
	}
	if err := d.tabLog.append(record); err != nil {
		log.Printf("daemon: tab list log: %v", err)
	}
}

func panePID(path string, index int) int {
	reply, err := pipe.SendRecv(path, "PANE_PID|"+strconv.Itoa(index))
	if err == nil {
		fields := strings.Split(strings.TrimSpace(reply), "|")
		if len(fields) == 3 && fields[0] == "PANE_PID" {
			if pid, err := strconv.Atoi(fields[2]); err == nil && pid > 0 {
				return pid
			}
		}
	}
	return 0
}

func (d *Daemon) requireSingleTab(name, path string) error {
	hint := fmt.Sprintf("deckpilot show %s --tabs", name)
	raw, err := d.listTabs(name, path)
	if err == nil {
		var tabs []tabInfo
		tabs, err = checkedTabs(raw)
		if err == nil {
			if len(tabs) == 1 {
				return nil
			}
			return fmt.Errorf("%s has %d tabs; specify --tab (see: %s)", name, len(tabs), hint)
		}
	}
	return fmt.Errorf("cannot verify a single tab for %s: %w (see: %s)", name, err, hint)
}
