package daemon

import (
	"errors"
	"testing"
	"time"
)

func TestCodexTypedInputIsNotSubmit(t *testing.T) {
	typed := "✨ Update available!\n› Reply CANARY_READY\n  ? for shortcuts"
	if got := codexSubmitState(typed, "› Ask Codex to do anything\n? for shortcuts", "Reply CANARY_READY"); got == SubmitOKCleared {
		t.Fatal("typing alone was reported as submission")
	}
}
func TestCodexSubmitRetry(t *testing.T) {
	typed := "✨ Update available!\n› Reply CANARY_READY\n  ? for shortcuts"
	submitted := "› Reply CANARY_READY\n• Working (0s • esc to interrupt)\n› Ask Codex to do anything\n  ? for shortcuts"
	t.Run("second enter submits", func(t *testing.T) {
		n := 0
		result, err := submitCodex(func() (string, error) {
			if n > 0 {
				return submitted, nil
			}
			return typed, nil
		}, func() error { n++; return nil }, "› Ask Codex to do anything\n? for shortcuts", "Reply CANARY_READY", 15*time.Millisecond, time.Millisecond)
		if err != nil || result.Status != SubmitOKCleared || n != 1 {
			t.Fatalf("result=%+v retries=%d err=%v", result, n, err)
		}
	})
	t.Run("still stuck", func(t *testing.T) {
		n := 0
		result, err := submitCodex(func() (string, error) { return typed, nil }, func() error { n++; return nil }, "› Ask Codex to do anything\n? for shortcuts", "Reply CANARY_READY", 15*time.Millisecond, time.Millisecond)
		if err != nil || result.Status != SubmitFailedStuck || n != 1 {
			t.Fatalf("result=%+v retries=%d err=%v", result, n, err)
		}
	})
	t.Run("empty composer alone", func(t *testing.T) {
		n := 0
		result, err := submitCodex(func() (string, error) { return "› Ask Codex to do anything\n? for shortcuts", nil }, func() error { n++; return errors.New("unexpected") }, "› Ask Codex to do anything\n? for shortcuts", "Reply CANARY_READY", 15*time.Millisecond, time.Millisecond)
		if err != nil || result.Status != SubmitUnconfirmed || n != 0 {
			t.Fatalf("result=%+v retries=%d err=%v", result, n, err)
		}
	})
}
func TestCodexOldResponseDoesNotProveNewSubmit(t *testing.T) {
	old := "› Reply CANARY_READY\n• CANARY_READY\n› Ask Codex to do anything\n? for shortcuts"
	if got := codexSubmitState(old, old, "Reply CANARY_READY"); got != SubmitUnconfirmed {
		t.Fatalf("old response accepted: %s", got)
	}
}
