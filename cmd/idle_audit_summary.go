package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"text/tabwriter"
)

type auditTotals struct {
	rows, comparable, unknown, excluded                            int
	falseIdleRows, missedRows, falseIdleIncidents, missedIncidents int
	delays                                                         []float64
}

func printAuditSummary(dir string, output io.Writer) error {
	paths, err := filepath.Glob(filepath.Join(dir, "audit-*.jsonl"))
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("idle-audit: no audit files in %s", dir)
	}
	groups := map[string]*auditTotals{"all": {}}
	var unavailable, inventoryErrors, empty int
	for _, path := range paths {
		err := readAuditRows(path, func(row auditRow) {
			if row.Session == "" {
				if row.Error != "" {
					unavailable++
				} else {
					empty++
				}
				return
			}
			if row.Error != "" {
				inventoryErrors++
			}
			position, agent := "unknown", row.Agent
			if row.Active != nil {
				position = "background"
				if *row.Active {
					position = "active"
				}
			}
			if agent == "" {
				agent = "unknown"
			}
			for _, key := range []string{"all", "session/" + row.Session, "agent/" + agent, "position/" + position} {
				if groups[key] == nil {
					groups[key] = &auditTotals{}
				}
				groups[key].add(row)
			}
		})
		if err != nil {
			return err
		}
	}
	fmt.Fprintf(output, "Files %d, daemon unavailable %d, inventory unavailable %d, empty snapshots %d\n", len(paths), unavailable, inventoryErrors, empty)
	w := tabwriter.NewWriter(output, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "GROUP\tROWS\tCOMPARABLE\tUNMATCHED\tOUT OF SCOPE\tFALSE IDLE ROWS\tFALSE IDLE INCIDENTS\tMISSED ROWS\tMISSED INCIDENTS\tDELAYS\tMEDIAN S\tMAX S")
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := groups[k]
		median, max := "-", "-"
		n := len(t.delays)
		if n > 0 {
			sort.Float64s(t.delays)
			median = fmt.Sprintf("%.3f", (t.delays[(n-1)/2]+t.delays[n/2])/2)
			max = fmt.Sprintf("%.3f", t.delays[n-1])
		}
		fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\t%s\n",
			k, t.rows, t.comparable, t.unknown, t.excluded, t.falseIdleRows, t.falseIdleIncidents,
			t.missedRows, t.missedIncidents, n, median, max)
	}
	return w.Flush()
}

func (t *auditTotals) add(row auditRow) {
	t.rows++
	switch row.Truth {
	case "working", "finished", "input_wait":
		t.comparable++
	case "out_of_scope":
		t.excluded++
	default:
		t.unknown++
	}
	switch row.Mismatch {
	case "false_idle":
		t.falseIdleRows++
		if row.Incident {
			t.falseIdleIncidents++
		}
	case "missed_completion":
		t.missedRows++
		if row.Incident {
			t.missedIncidents++
		}
	}
	if row.Delay != nil {
		t.delays = append(t.delays, *row.Delay)
	}
}

func readAuditRows(path string, visit func(auditRow)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	for {
		var row auditRow
		err = dec.Decode(&row)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		visit(row)
	}
}
