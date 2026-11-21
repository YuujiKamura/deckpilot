package daemon

import (
	"strings"
	"time"
)

// codexScreen identifies the Codex composer, including its shortcut footer.
func codexScreen(s string) bool {
	return strings.Contains(s, "›") && strings.Contains(s, "for shortcuts")
}

// codexSubmitState requires an empty composer and a new response after the
// submitted prompt. A redraw, notification, or echoed input is insufficient.
func codexSubmitState(screen, baseline, message string) SubmitStatus {
	lines := strings.Split(screen, "\n")
	last := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "›") {
			last = i
		}
	}
	if last < 0 || !strings.Contains(strings.Join(lines[last+1:], "\n"), "for shortcuts") {
		return SubmitUnconfirmed
	}
	input := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[last]), "›"))
	if input != "" && input != "Ask Codex to do anything" {
		if strings.HasPrefix(strings.Join(strings.Fields(message), " "), strings.Join(strings.Fields(input), " ")) {
			return SubmitFailedStuck
		}
		return SubmitUnconfirmed
	}
	// A submitted user line must precede a new working or response line.
	probe := []rune(strings.Join(strings.Fields(message), " "))
	if len(probe) > 20 {
		probe = probe[:20]
	}
	if len(probe) == 0 {
		return SubmitUnconfirmed
	}
	user := -1
	count := 0
	for i := 0; i < last; i++ {
		line := strings.Join(strings.Fields(strings.TrimSpace(lines[i])), " ")
		if strings.HasPrefix(line, "› "+string(probe)) {
			user = i
			count++
		}
	}
	oldCount := 0
	for _, line := range strings.Split(baseline, "\n") {
		if strings.HasPrefix(strings.Join(strings.Fields(strings.TrimSpace(line)), " "), "› "+string(probe)) {
			oldCount++
		}
	}
	if user < 0 || count <= oldCount {
		return SubmitUnconfirmed
	}
	for _, line := range lines[user+1 : last] {
		if strings.HasPrefix(strings.TrimSpace(line), "•") {
			return SubmitOKCleared
		}
	}
	return SubmitUnconfirmed
}

// submitCodex retries only while the composer visibly retains the input.
func submitCodex(tail func() (string, error), enter func() error, baseline, message string, timeout, interval time.Duration) (SubmitResult, error) {
	start := time.Now()
	for attempt := 0; attempt < 2; attempt++ {
		deadline := time.Now().Add(timeout)
		last := SubmitResult{Status: SubmitUnconfirmed}
		for time.Now().Before(deadline) {
			screen, err := tail()
			if err == nil && screen != "" {
				last = SubmitResult{Status: codexSubmitState(screen, baseline, message), Evidence: tailLines(screen, 40)}
				if last.Status == SubmitOKCleared {
					last.ElapsedMs = int(time.Since(start).Milliseconds())
					return last, nil
				}
			}
			time.Sleep(interval)
		}
		if last.Status != SubmitFailedStuck || attempt != 0 {
			last.ElapsedMs = int(time.Since(start).Milliseconds())
			return last, nil
		}
		if err := enter(); err != nil {
			return last, err
		}
	}
	return SubmitResult{Status: SubmitUnconfirmed}, nil
}
