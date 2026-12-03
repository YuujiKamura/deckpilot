package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func newTestKnockStore(t *testing.T) *RoleStore {
	t.Helper()
	tempHome := t.TempDir()
	old := daemonUserHome
	t.Cleanup(func() { daemonUserHome = old })
	daemonUserHome = func() (string, error) { return tempHome, nil }
	return NewRoleStore()
}

func mustUpsertRole(t *testing.T, store *RoleStore, r Role) Role {
	t.Helper()
	saved, err := store.Upsert(r)
	if err != nil {
		t.Fatalf("Upsert(%q) failed: %v", r.Name, err)
	}
	return saved
}

func TestEvaluateAndKnock_NotFound(t *testing.T) {
	store := newTestKnockStore(t)
	outcome := EvaluateAndKnock(store, KnockDeps{}, "missing", false)
	if outcome.Status != "not_found" || outcome.Role != "missing" {
		t.Fatalf("got %+v, want status=not_found role=missing", outcome)
	}
}

func TestEvaluateAndKnock_SkippedDisabled(t *testing.T) {
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "worker",
		Session:     "s1",
		IntervalSec: 60,
		Enabled:     false,
	})
	outcome := EvaluateAndKnock(store, KnockDeps{}, "worker", false)
	if outcome.Status != "skipped_disabled" {
		t.Fatalf("got %+v, want skipped_disabled", outcome)
	}
}

func TestEvaluateAndKnock_SkippedInterval(t *testing.T) {
	baseTime := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	t.Run("manual_only_zero_interval", func(t *testing.T) {
		store := newTestKnockStore(t)
		mustUpsertRole(t, store, Role{
			Name:        "manual",
			Session:     "s1",
			IntervalSec: 0,
			Enabled:     true,
		})
		outcome := EvaluateAndKnock(store, KnockDeps{
			Now: func() time.Time { return baseTime },
		}, "manual", false)
		if outcome.Status != "skipped_interval" {
			t.Fatalf("got %+v, want skipped_interval", outcome)
		}
		if outcome.Detail != "manual-only (interval_sec=0)" {
			t.Fatalf("got detail %q, want manual-only (interval_sec=0)", outcome.Detail)
		}
	})

	t.Run("not_yet_due", func(t *testing.T) {
		store := newTestKnockStore(t)
		mustUpsertRole(t, store, Role{
			Name:        "periodic",
			Session:     "s1",
			IntervalSec: 300,
			Enabled:     true,
			LastKnockAt: baseTime.Add(-120 * time.Second),
		})
		outcome := EvaluateAndKnock(store, KnockDeps{
			Now: func() time.Time { return baseTime },
		}, "periodic", false)
		if outcome.Status != "skipped_interval" {
			t.Fatalf("got %+v, want skipped_interval", outcome)
		}
	})

	t.Run("cooldown_after_skipped_gate", func(t *testing.T) {
		store := newTestKnockStore(t)
		mustUpsertRole(t, store, Role{
			Name:        "gated",
			Session:     "s1",
			IntervalSec: 60,
			GateCmd:     "check-queue",
			Enabled:     true,
		})
		now := baseTime
		gateRuns := 0
		deps := KnockDeps{
			Now:          func() time.Time { return now },
			SessionState: func(string) (string, bool) { return "idle", true },
			RunGate: func(ctx context.Context, workDir, cmd string) (int, string, error) {
				gateRuns++
				return 1, "empty", nil
			},
		}

		first := EvaluateAndKnock(store, deps, "gated", false)
		if first.Status != "skipped_gate" {
			t.Fatalf("first call got %+v, want skipped_gate", first)
		}
		if gateRuns != 1 {
			t.Fatalf("expected gateRuns=1, got %d", gateRuns)
		}

		// 10s later (within IntervalSec=60): must return skipped_interval without re-running gate.
		now = baseTime.Add(10 * time.Second)
		second := EvaluateAndKnock(store, deps, "gated", false)
		if second.Status != "skipped_interval" {
			t.Fatalf("second call got %+v, want skipped_interval", second)
		}
		if gateRuns != 1 {
			t.Fatalf("gate should not re-run within IntervalSec, got gateRuns=%d", gateRuns)
		}
	})
}

func TestEvaluateAndKnock_SkippedUnbound(t *testing.T) {
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "unbound",
		Session:     "",
		IntervalSec: 60,
		Enabled:     true,
	})
	outcome := EvaluateAndKnock(store, KnockDeps{}, "unbound", false)
	if outcome.Status != "skipped_unbound" {
		t.Fatalf("got %+v, want skipped_unbound", outcome)
	}
	got, _ := store.Get("unbound")
	if got.LastKnockStatus != "skipped_unbound" {
		t.Fatalf("LastKnockStatus = %q, want skipped_unbound", got.LastKnockStatus)
	}
}

func TestEvaluateAndKnock_SkippedDead(t *testing.T) {
	cases := []struct {
		name   string
		status string
		exists bool
	}{
		{"missing_session", "", false},
		{"dead_session", "dead", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestKnockStore(t)
			mustUpsertRole(t, store, Role{
				Name:        "worker",
				Session:     "s1",
				IntervalSec: 60,
				Enabled:     true,
			})
			outcome := EvaluateAndKnock(store, KnockDeps{
				SessionState: func(string) (string, bool) { return tc.status, tc.exists },
			}, "worker", false)
			if outcome.Status != "skipped_dead" {
				t.Fatalf("got %+v, want skipped_dead", outcome)
			}
			got, _ := store.Get("worker")
			if got.LastKnockStatus != "skipped_dead" {
				t.Fatalf("LastKnockStatus = %q, want skipped_dead", got.LastKnockStatus)
			}
		})
	}
}

func TestEvaluateAndKnock_SkippedBusy(t *testing.T) {
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "worker",
		Session:     "s1",
		IntervalSec: 60,
		Enabled:     true,
	})
	outcome := EvaluateAndKnock(store, KnockDeps{
		SessionState: func(string) (string, bool) { return "active", true },
	}, "worker", false)
	if outcome.Status != "skipped_busy" {
		t.Fatalf("got %+v, want skipped_busy", outcome)
	}
	if outcome.Detail != "session status=active" {
		t.Fatalf("got detail %q, want session status=active", outcome.Detail)
	}
	got, _ := store.Get("worker")
	if got.LastKnockStatus != "skipped_busy" {
		t.Fatalf("LastKnockStatus = %q, want skipped_busy", got.LastKnockStatus)
	}
}

func TestEvaluateAndKnock_RecycleNeeded(t *testing.T) {
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "worker",
		Session:     "s1",
		IntervalSec: 60,
		MaxKnocks:   5,
		KnockCount:  5,
		Enabled:     true,
	})
	outcome := EvaluateAndKnock(store, KnockDeps{
		SessionState: func(string) (string, bool) { return "idle", true },
	}, "worker", false)
	if outcome.Status != "recycle_needed" {
		t.Fatalf("got %+v, want recycle_needed", outcome)
	}
	if !outcome.RecycleHint {
		t.Fatalf("expected RecycleHint=true")
	}
	if !strings.Contains(outcome.Detail, "max_knocks=5") {
		t.Fatalf("unexpected detail: %q", outcome.Detail)
	}
	got, _ := store.Get("worker")
	if got.LastKnockStatus != "recycle_needed" {
		t.Fatalf("LastKnockStatus = %q, want recycle_needed", got.LastKnockStatus)
	}
}

func TestEvaluateAndKnock_SkippedGate(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 30, 0, 0, time.UTC)

	t.Run("exit_1_skip", func(t *testing.T) {
		store := newTestKnockStore(t)
		mustUpsertRole(t, store, Role{
			Name:        "worker",
			Session:     "s1",
			IntervalSec: 60,
			GateCmd:     "check-queue",
			Enabled:     true,
		})
		sendCalled := false
		outcome := EvaluateAndKnock(store, KnockDeps{
			Now:          func() time.Time { return now },
			SessionState: func(string) (string, bool) { return "idle", true },
			RunGate: func(ctx context.Context, workDir, cmd string) (int, string, error) {
				return 1, "  no pending tasks  ", nil
			},
			SendKnock: func(session, tab, prompt string) error {
				sendCalled = true
				return nil
			},
		}, "worker", false)

		if sendCalled {
			t.Fatalf("SendKnock should not be called when gate fails")
		}
		if outcome.Status != "skipped_gate" {
			t.Fatalf("got %+v, want skipped_gate", outcome)
		}
		if outcome.GateStatus != "skip" || outcome.GateOutput != "no pending tasks" {
			t.Fatalf("unexpected gate fields: %+v", outcome)
		}
		got, _ := store.Get("worker")
		if got.LastGateStatus != "skip" || got.LastGateOutput != "no pending tasks" || got.LastKnockStatus != "skipped_gate" || !got.LastGateAt.Equal(now) {
			t.Fatalf("unexpected stored role state: %+v", got)
		}
	})

	t.Run("timeout_or_spawn_error", func(t *testing.T) {
		store := newTestKnockStore(t)
		mustUpsertRole(t, store, Role{
			Name:        "worker",
			Session:     "s1",
			IntervalSec: 60,
			GateCmd:     "bad-cmd",
			Enabled:     true,
		})
		outcome := EvaluateAndKnock(store, KnockDeps{
			Now:          func() time.Time { return now },
			SessionState: func(string) (string, bool) { return "idle", true },
			RunGate: func(ctx context.Context, workDir, cmd string) (int, string, error) {
				return -1, "", context.DeadlineExceeded
			},
		}, "worker", false)

		if outcome.Status != "skipped_gate" || outcome.GateStatus != "error" {
			t.Fatalf("got %+v, want status=skipped_gate gate_status=error", outcome)
		}
		got, _ := store.Get("worker")
		if got.LastGateStatus != "error" || got.LastKnockStatus != "skipped_gate" {
			t.Fatalf("unexpected stored role state: %+v", got)
		}
	})
}

func TestEvaluateAndKnock_SentWithGatePlaceholder(t *testing.T) {
	now := time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "reviewer",
		Session:     "s1",
		Tab:         "0",
		WorkDir:     `C:\repo`,
		KnockPrompt: "Please review PRs: {{gate_output}}",
		IntervalSec: 60,
		GateCmd:     "list-prs",
		MaxKnocks:   2,
		KnockCount:  1,
		Enabled:     true,
	})

	var gotSession, gotTab, gotPrompt, gotWorkDir, gotCmd string
	outcome := EvaluateAndKnock(store, KnockDeps{
		Now:          func() time.Time { return now },
		SessionState: func(string) (string, bool) { return "idle", true },
		RunGate: func(ctx context.Context, workDir, cmd string) (int, string, error) {
			gotWorkDir = workDir
			gotCmd = cmd
			return 0, "PR #42, PR #43", nil
		},
		SendKnock: func(session, tab, prompt string) error {
			gotSession = session
			gotTab = tab
			gotPrompt = prompt
			return nil
		},
	}, "reviewer", false)

	if outcome.Status != "sent" {
		t.Fatalf("got %+v, want sent", outcome)
	}
	if outcome.GateStatus != "pass" || outcome.GateOutput != "PR #42, PR #43" {
		t.Fatalf("unexpected gate outcome: %+v", outcome)
	}
	if !outcome.RecycleHint {
		t.Fatalf("expected RecycleHint=true when KnockCount reaches MaxKnocks")
	}
	if gotWorkDir != `C:\repo` || gotCmd != "list-prs" {
		t.Fatalf("gate args = (%q, %q), want (C:\\repo, list-prs)", gotWorkDir, gotCmd)
	}
	if gotSession != "s1" || gotTab != "0" || gotPrompt != "Please review PRs: PR #42, PR #43" {
		t.Fatalf("send args = (%q, %q, %q)", gotSession, gotTab, gotPrompt)
	}

	stored, _ := store.Get("reviewer")
	if stored.KnockCount != 2 || !stored.LastKnockAt.Equal(now) || !stored.LastGateAt.Equal(now) || stored.LastGateStatus != "pass" || stored.LastKnockStatus != "sent" {
		t.Fatalf("unexpected stored role: %+v", stored)
	}
}

func TestEvaluateAndKnock_SentWithDefaultGateAppend(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "builder",
		Session:     "s2",
		IntervalSec: 60,
		GateCmd:     "check-build",
		Enabled:     true,
	})

	var gotPrompt string
	outcome := EvaluateAndKnock(store, KnockDeps{
		Now:          func() time.Time { return now },
		SessionState: func(string) (string, bool) { return "idle", true },
		RunGate: func(ctx context.Context, workDir, cmd string) (int, string, error) {
			return 0, "3 commits ready", nil
		},
		SendKnock: func(session, tab, prompt string) error {
			gotPrompt = prompt
			return nil
		},
	}, "builder", false)

	if outcome.Status != "sent" {
		t.Fatalf("got %+v, want sent", outcome)
	}
	wantPrompt := "Periodic knock: check pending tasks and proceed.\n[gate]\n3 commits ready"
	if gotPrompt != wantPrompt {
		t.Fatalf("got prompt %q, want %q", gotPrompt, wantPrompt)
	}
}

func TestEvaluateAndKnock_ForceBypassesGuards(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "locked",
		Session:     "s1",
		KnockPrompt: "Wake up {{gate_output}}",
		IntervalSec: 3600,
		GateCmd:     "should-not-run",
		MaxKnocks:   3,
		KnockCount:  3,
		LastKnockAt: now.Add(-10 * time.Second),
		Enabled:     false,
	})

	gateCalled := false
	var gotPrompt string
	outcome := EvaluateAndKnock(store, KnockDeps{
		Now:          func() time.Time { return now },
		SessionState: func(string) (string, bool) { return "active", true },
		RunGate: func(ctx context.Context, workDir, cmd string) (int, string, error) {
			gateCalled = true
			return 1, "blocked", nil
		},
		SendKnock: func(session, tab, prompt string) error {
			gotPrompt = prompt
			return nil
		},
	}, "locked", true)

	if gateCalled {
		t.Fatalf("gate should be bypassed when force=true")
	}
	if outcome.Status != "sent" {
		t.Fatalf("got %+v, want sent", outcome)
	}
	if outcome.GateStatus != "bypassed" {
		t.Fatalf("got GateStatus=%q, want bypassed", outcome.GateStatus)
	}
	if !outcome.RecycleHint {
		t.Fatalf("expected RecycleHint=true when KnockCount >= MaxKnocks")
	}
	if gotPrompt != "Wake up" {
		t.Fatalf("got prompt %q, want %q", gotPrompt, "Wake up")
	}
	stored, _ := store.Get("locked")
	if stored.KnockCount != 4 || stored.LastGateStatus != "bypassed" || stored.LastKnockStatus != "sent" {
		t.Fatalf("unexpected stored role: %+v", stored)
	}
}

func TestEvaluateAndKnock_SendError(t *testing.T) {
	store := newTestKnockStore(t)
	mustUpsertRole(t, store, Role{
		Name:        "worker",
		Session:     "s1",
		IntervalSec: 60,
		Enabled:     true,
	})

	outcome := EvaluateAndKnock(store, KnockDeps{
		SessionState: func(string) (string, bool) { return "idle", true },
		SendKnock: func(session, tab, prompt string) error {
			return errors.New("pipe closed")
		},
	}, "worker", false)

	if outcome.Status != "error" || outcome.Detail != "pipe closed" {
		t.Fatalf("got %+v, want status=error detail='pipe closed'", outcome)
	}
	stored, _ := store.Get("worker")
	if stored.KnockCount != 0 || stored.LastKnockStatus != "error" {
		t.Fatalf("unexpected stored role: %+v", stored)
	}
}
