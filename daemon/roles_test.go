package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withRolesHome(t *testing.T) string {
	t.Helper()
	tempHome := t.TempDir()
	old := daemonUserHome
	t.Cleanup(func() { daemonUserHome = old })
	daemonUserHome = func() (string, error) { return tempHome, nil }
	return tempHome
}

func TestValidateRoleName(t *testing.T) {
	valid := []string{
		"a",
		"0",
		"builder",
		"worker-1",
		"qa_agent_2",
		strings.Repeat("a", 48),
	}
	for _, name := range valid {
		if err := ValidateRoleName(name); err != nil {
			t.Errorf("ValidateRoleName(%q) unexpected error: %v", name, err)
		}
	}

	invalid := []string{
		"",
		"Builder",
		"QA",
		"has space",
		"leading-space ",
		"../escape",
		"a/b",
		`a\b`,
		"-leading-dash",
		"_leading_underscore",
		"dot.name",
		strings.Repeat("a", 49),
	}
	for _, name := range invalid {
		if err := ValidateRoleName(name); err == nil {
			t.Errorf("ValidateRoleName(%q) expected error, got nil", name)
		}
	}
}

func TestRoleStore_UpsertGetListAndReload(t *testing.T) {
	home := withRolesHome(t)
	s := NewRoleStore()

	// Validation rejections.
	if _, err := s.Upsert(Role{Name: "Bad Name"}); err == nil {
		t.Fatal("expected error for invalid role name")
	}
	if _, err := s.Upsert(Role{Name: "valid", IntervalSec: -1}); err == nil {
		t.Fatal("expected error for negative IntervalSec")
	}
	if _, err := s.Upsert(Role{Name: "valid", GateTimeoutSec: -5}); err == nil {
		t.Fatal("expected error for negative GateTimeoutSec")
	}
	if _, err := s.Upsert(Role{Name: "valid", MaxKnocks: -2}); err == nil {
		t.Fatal("expected error for negative MaxKnocks")
	}

	// Insert out of alphabetical order to verify List sorting.
	_, err := s.Upsert(Role{
		Name:        "zeta",
		Description: "last role",
		Session:     "sess-z",
		IntervalSec: 60,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("Upsert zeta: %v", err)
	}
	alpha, err := s.Upsert(Role{
		Name:           "alpha",
		Description:    "first role",
		Session:        "sess-a",
		Tab:            "tab-1",
		WorkDir:        "/work/alpha",
		AgentCmd:       "codex",
		KnockPrompt:    "check status",
		IntervalSec:    30,
		GateCmd:        "git status --short",
		GateTimeoutSec: 10,
		MaxKnocks:      5,
		Enabled:        true,
	})
	if err != nil {
		t.Fatalf("Upsert alpha: %v", err)
	}
	if alpha.UpdatedAt.IsZero() {
		t.Fatal("expected Upsert to set UpdatedAt")
	}

	// Verify sidecar file exists on disk.
	alphaPath := filepath.Join(home, ".deckpilot", "roles", "alpha.json")
	if _, err := os.Stat(alphaPath); err != nil {
		t.Fatalf("expected persisted file at %s, err=%v", alphaPath, err)
	}

	// Get existing & missing.
	got, ok := s.Get("alpha")
	if !ok {
		t.Fatal("expected alpha to exist")
	}
	if got.Description != "first role" || got.Tab != "tab-1" || got.MaxKnocks != 5 {
		t.Errorf("Get(alpha) mismatch: %+v", got)
	}
	if _, ok := s.Get("missing"); ok {
		t.Fatal("expected missing role to return ok=false")
	}

	// List must be sorted ascending by Name.
	list := s.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 roles, got %d", len(list))
	}
	if list[0].Name != "alpha" || list[1].Name != "zeta" {
		t.Fatalf("expected [alpha, zeta], got [%s, %s]", list[0].Name, list[1].Name)
	}

	// Corrupt file in rolesDir must not break reload.
	if err := os.WriteFile(filepath.Join(rolesDir(), "corrupt.json"), []byte("{bad"), 0o644); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	// Fresh RoleStore reloads persisted roles from disk.
	reloaded := NewRoleStore()
	rList := reloaded.List()
	if len(rList) != 2 {
		t.Fatalf("reloaded store expected 2 roles, got %d", len(rList))
	}
	rAlpha, ok := reloaded.Get("alpha")
	if !ok {
		t.Fatal("reloaded store missing alpha")
	}
	if rAlpha.WorkDir != "/work/alpha" || rAlpha.GateCmd != "git status --short" || !rAlpha.Enabled {
		t.Errorf("reloaded alpha lost fields: %+v", rAlpha)
	}
}

func TestRoleStore_UpsertPreservesRuntimeCounters(t *testing.T) {
	withRolesHome(t)
	s := NewRoleStore()

	if _, err := s.Upsert(Role{
		Name:        "runner",
		Description: "v1",
		IntervalSec: 30,
		Enabled:     true,
	}); err != nil {
		t.Fatalf("Upsert v1: %v", err)
	}

	knockAt := time.Date(2026, 12, 3, 19, 0, 0, 0, time.UTC)
	gateAt := time.Date(2026, 12, 3, 18, 59, 0, 0, time.UTC)
	if _, err := s.RecordKnockResult("runner", func(r *Role) {
		r.KnockCount = 3
		r.LastKnockAt = knockAt
		r.LastGateAt = gateAt
		r.LastGateStatus = "pass"
		r.LastGateOutput = "dirty"
		r.LastKnockStatus = "sent"
	}); err != nil {
		t.Fatalf("RecordKnockResult: %v", err)
	}

	// Config update with zero KnockCount preserves runtime fields.
	updated, err := s.Upsert(Role{
		Name:        "runner",
		Description: "v2",
		IntervalSec: 45,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("Upsert v2: %v", err)
	}
	if updated.Description != "v2" || updated.IntervalSec != 45 {
		t.Errorf("config fields not updated: %+v", updated)
	}
	if updated.KnockCount != 3 ||
		!updated.LastKnockAt.Equal(knockAt) ||
		!updated.LastGateAt.Equal(gateAt) ||
		updated.LastGateStatus != "pass" ||
		updated.LastGateOutput != "dirty" ||
		updated.LastKnockStatus != "sent" {
		t.Errorf("runtime counters were not preserved: %+v", updated)
	}

	// Explicit KnockCount > 0 replaces runtime fields.
	overwritten, err := s.Upsert(Role{
		Name:       "runner",
		KnockCount: 7,
	})
	if err != nil {
		t.Fatalf("Upsert overwrite: %v", err)
	}
	if overwritten.KnockCount != 7 {
		t.Errorf("expected KnockCount=7, got %d", overwritten.KnockCount)
	}
}

func TestRoleStore_BindSetEnabledRemoveAndRecordKnock(t *testing.T) {
	withRolesHome(t)
	s := NewRoleStore()

	if _, err := s.Upsert(Role{
		Name:    "worker-1",
		Enabled: false,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// Bind errors.
	if _, err := s.Bind("worker-1", "", "tab-0"); err == nil {
		t.Fatal("expected error for empty session in Bind")
	}
	if _, err := s.Bind("missing", "sess-1", "tab-0"); err == nil {
		t.Fatal("expected error for missing role in Bind")
	}

	// Bind success.
	bound, err := s.Bind("worker-1", "sess-1", "tab-2")
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if bound.Session != "sess-1" || bound.Tab != "tab-2" {
		t.Errorf("Bind fields mismatch: %+v", bound)
	}

	// SetEnabled errors and success.
	if _, err := s.SetEnabled("missing", true); err == nil {
		t.Fatal("expected error for missing role in SetEnabled")
	}
	enabledRole, err := s.SetEnabled("worker-1", true)
	if err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if !enabledRole.Enabled {
		t.Fatal("expected Enabled=true")
	}

	// RecordKnockResult error and success.
	if _, err := s.RecordKnockResult("missing", func(r *Role) { r.KnockCount++ }); err == nil {
		t.Fatal("expected error for missing role in RecordKnockResult")
	}
	now := time.Now().UTC().Truncate(time.Second)
	knocked, err := s.RecordKnockResult("worker-1", func(r *Role) {
		r.KnockCount++
		r.LastKnockAt = now
		r.LastKnockStatus = "ok"
	})
	if err != nil {
		t.Fatalf("RecordKnockResult: %v", err)
	}
	if knocked.KnockCount != 1 || knocked.LastKnockStatus != "ok" || !knocked.LastKnockAt.Equal(now) {
		t.Errorf("RecordKnockResult mismatch: %+v", knocked)
	}

	// Reload from disk to verify Bind/SetEnabled/RecordKnockResult all persisted.
	reloaded := NewRoleStore()
	got, ok := reloaded.Get("worker-1")
	if !ok {
		t.Fatal("reloaded store missing worker-1")
	}
	if got.Session != "sess-1" || got.Tab != "tab-2" || !got.Enabled || got.KnockCount != 1 {
		t.Errorf("reloaded worker-1 mismatch: %+v", got)
	}

	// Remove non-existent role fails.
	if err := s.Remove("does-not-exist"); err == nil {
		t.Fatal("expected error removing non-existent role")
	}

	// Remove existing role deletes from memory and disk.
	if err := s.Remove("worker-1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, ok := s.Get("worker-1"); ok {
		t.Fatal("worker-1 should be removed from memory")
	}
	if _, err := os.Stat(rolePath("worker-1")); !os.IsNotExist(err) {
		t.Fatalf("worker-1 sidecar should be removed from disk, stat err=%v", err)
	}
}

func TestResolveReportTargetAndRecordReport(t *testing.T) {
	withRolesHome(t)
	s := NewRoleStore()
	if _, err := s.Upsert(Role{
		Name:     "hub",
		Session:  "ghostty-7816",
		Tab:      "id=t_001",
		Enabled:  true,
	}); err != nil {
		t.Fatalf("Upsert hub: %v", err)
	}
	if _, err := s.Upsert(Role{
		Name:     "worker",
		Session:  "ghostty-13040",
		Tab:      "id=t_003",
		ReportTo: "role:hub",
		Enabled:  true,
	}); err != nil {
		t.Fatalf("Upsert worker: %v", err)
	}

	// Session only
	sess, tab, err := ResolveReportTarget("ghostty-7816", s)
	if err != nil || sess != "ghostty-7816" || tab != "" {
		t.Fatalf("session-only failed: sess=%q tab=%q err=%v", sess, tab, err)
	}
	// Session + tab
	sess, tab, err = ResolveReportTarget("ghostty-7816:id=t_001", s)
	if err != nil || sess != "ghostty-7816" || tab != "id=t_001" {
		t.Fatalf("session:tab failed: sess=%q tab=%q err=%v", sess, tab, err)
	}
	// Role reference
	sess, tab, err = ResolveReportTarget("role:hub", s)
	if err != nil || sess != "ghostty-7816" || tab != "id=t_001" {
		t.Fatalf("role:hub failed: sess=%q tab=%q err=%v", sess, tab, err)
	}
	// Missing role reference
	if _, _, err := ResolveReportTarget("role:missing", s); err == nil {
		t.Fatal("expected error for missing role target")
	}

	// RecordReport stamps LastReportAt and persists across Upsert
	now := time.Now().UTC().Truncate(time.Second)
	rep, err := s.RecordReport("worker", now)
	if err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	if !rep.LastReportAt.Equal(now) {
		t.Fatalf("expected LastReportAt=%v, got %v", now, rep.LastReportAt)
	}
	reup, err := s.Upsert(Role{
		Name:     "worker",
		Session:  "ghostty-13040",
		Tab:      "id=t_003",
		ReportTo: "ghostty-7816",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("Upsert preserve LastReportAt: %v", err)
	}
	if !reup.LastReportAt.Equal(now) {
		t.Fatalf("expected LastReportAt preserved=%v, got %v", now, reup.LastReportAt)
	}
}

func TestEnsureRoleSystemPromptFile(t *testing.T) {
	withRolesHome(t)
	r := Role{
		Name:        "kiseizu-chief",
		Label:       "指揮官・スキル整理",
		Description: "ロングラン指摘を束ねて作業役を指揮しスキルへ昇格する",
		WorkDir:     `C:\Users\yuuji`,
		ReportTo:    "ghostty-7816",
		KnockPrompt: "まず _作業状況.md を確認せよ",
	}
	path, err := EnsureRoleSystemPromptFile(r)
	if err != nil {
		t.Fatalf("EnsureRoleSystemPromptFile: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated prompt: %v", err)
	}
	s := string(body)
	for _, want := range []string{"指揮官・スキル整理", "kiseizu-chief", "deckpilot role report", "まず _作業状況.md を確認せよ"} {
		if !strings.Contains(s, want) {
			t.Fatalf("generated prompt missing %q:\n%s", want, s)
		}
	}

	// Hand-edited file (without auto-generated marker) must NOT be overwritten.
	customContent := "# Handcrafted Role Charter\nNever overwrite me.\n"
	if err := os.WriteFile(path, []byte(customContent), 0o644); err != nil {
		t.Fatalf("write custom prompt: %v", err)
	}
	path2, err := EnsureRoleSystemPromptFile(r)
	if err != nil || path2 != path {
		t.Fatalf("EnsureRoleSystemPromptFile second call: path=%q err=%v", path2, err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != customContent {
		t.Fatalf("hand-edited prompt was overwritten: %q", string(got))
	}

	// Explicit SystemPromptFile bypasses auto-generation.
	r.SystemPromptFile = `C:\custom\charter.md`
	gotCustom, err := EnsureRoleSystemPromptFile(r)
	if err != nil || gotCustom != `C:\custom\charter.md` {
		t.Fatalf("explicit SystemPromptFile failed: got=%q err=%v", gotCustom, err)
	}
}
