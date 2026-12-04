package daemon

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Role represents a named agent role bound to a deckpilot session/tab
// with optional periodic knock and gate command configuration.
type Role struct {
	Name            string    `json:"name"`
	Description     string    `json:"description,omitempty"`
	Session         string    `json:"session,omitempty"`
	Tab             string    `json:"tab,omitempty"`
	WorkDir         string    `json:"work_dir,omitempty"`
	AgentCmd        string    `json:"agent_cmd,omitempty"`
	Model           string    `json:"model,omitempty"`
	Color           string    `json:"color,omitempty"`
	ReportTo        string    `json:"report_to,omitempty"`
	KnockPrompt     string    `json:"knock_prompt,omitempty"`
	IntervalSec     int       `json:"interval_sec,omitempty"`
	GateCmd         string    `json:"gate_cmd,omitempty"`
	GateTimeoutSec  int       `json:"gate_timeout_sec,omitempty"`
	MaxKnocks       int       `json:"max_knocks,omitempty"`
	Enabled         bool      `json:"enabled"`
	KnockCount      int       `json:"knock_count"`
	LastKnockAt     time.Time `json:"last_knock_at,omitempty"`
	LastGateAt      time.Time `json:"last_gate_at,omitempty"`
	LastGateStatus  string    `json:"last_gate_status,omitempty"`
	LastGateOutput  string    `json:"last_gate_output,omitempty"`
	LastKnockStatus string    `json:"last_knock_status,omitempty"`
	LastReportAt    time.Time `json:"last_report_at,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ValidateRoleName checks that name is 1..48 ASCII characters, starts with
// [a-z0-9], and contains only [a-z0-9_-] (preventing path traversal and
// whitespace).
func ValidateRoleName(name string) error {
	if len(name) == 0 || len(name) > 48 {
		return fmt.Errorf("invalid role name %q: length must be 1..48", name)
	}
	first := name[0]
	if !((first >= 'a' && first <= 'z') || (first >= '0' && first <= '9')) {
		return fmt.Errorf("invalid role name %q: must start with [a-z0-9]", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '_' && c != '-' {
			return fmt.Errorf("invalid role name %q: only [a-z0-9_-] allowed", name)
		}
	}
	return nil
}

// rolesDir returns the per-instance directory holding role JSON sidecars.
func rolesDir() string {
	return filepath.Join(instanceStateDir(), "roles")
}

// rolePath returns the on-disk JSON path for a validated role name.
func rolePath(name string) string {
	return filepath.Join(rolesDir(), name+".json")
}

// RoleStore manages persisted Role records in memory and on disk.
type RoleStore struct {
	mu    sync.Mutex
	roles map[string]*Role
}

// NewRoleStore creates a RoleStore and loads any existing *.json sidecars
// from rolesDir(). Missing directories or corrupt files are non-fatal and
// logged as warnings.
func NewRoleStore() *RoleStore {
	s := &RoleStore{
		roles: make(map[string]*Role),
	}
	s.loadFromDisk()
	return s
}

func (s *RoleStore) loadFromDisk() {
	dir := rolesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("daemon: roles load dir %s: %v", dir, err)
		}
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fileName := e.Name()
		if filepath.Ext(fileName) != ".json" {
			continue
		}
		path := filepath.Join(dir, fileName)
		body, err := os.ReadFile(path)
		if err != nil {
			log.Printf("daemon: roles read %s: %v", path, err)
			continue
		}
		var role Role
		if err := json.Unmarshal(body, &role); err != nil {
			log.Printf("daemon: roles parse %s: %v (skipping)", path, err)
			continue
		}
		if role.Name == "" {
			role.Name = fileName[:len(fileName)-len(".json")]
		}
		if err := ValidateRoleName(role.Name); err != nil {
			log.Printf("daemon: roles invalid name in %s: %v (skipping)", path, err)
			continue
		}
		stored := role
		s.roles[stored.Name] = &stored
	}
}

// persistRole writes r atomically to <rolesDir>/<name>.json via temp file +
// rename, falling back to a direct write if rename fails.
func persistRole(r *Role) error {
	dir := rolesDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("role mkdir: %w", err)
	}
	body, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("role marshal: %w", err)
	}
	path := rolePath(r.Name)

	tmp, err := os.CreateTemp(dir, r.Name+".*.tmp")
	if err == nil {
		tmpPath := tmp.Name()
		_, writeErr := tmp.Write(body)
		closeErr := tmp.Close()
		if writeErr == nil && closeErr == nil {
			if err := os.Rename(tmpPath, path); err == nil {
				return nil
			}
		}
		_ = os.Remove(tmpPath)
	}

	if err := os.WriteFile(path, body, 0o644); err != nil {
		return fmt.Errorf("role write %s: %w", path, err)
	}
	return nil
}

// Upsert validates and inserts or updates a role, preserving runtime knock/gate
// state when updating an existing role unless r.KnockCount > 0.
func (s *RoleStore) Upsert(r Role) (Role, error) {
	if err := ValidateRoleName(r.Name); err != nil {
		return Role{}, err
	}
	if r.IntervalSec < 0 {
		return Role{}, fmt.Errorf("interval_sec must be >= 0, got %d", r.IntervalSec)
	}
	if r.GateTimeoutSec < 0 {
		return Role{}, fmt.Errorf("gate_timeout_sec must be >= 0, got %d", r.GateTimeoutSec)
	}
	if r.MaxKnocks < 0 {
		return Role{}, fmt.Errorf("max_knocks must be >= 0, got %d", r.MaxKnocks)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.roles[r.Name]; ok && r.KnockCount <= 0 {
		r.KnockCount = existing.KnockCount
		r.LastKnockAt = existing.LastKnockAt
		r.LastGateAt = existing.LastGateAt
		r.LastGateStatus = existing.LastGateStatus
		r.LastGateOutput = existing.LastGateOutput
		r.LastKnockStatus = existing.LastKnockStatus
		r.LastReportAt = existing.LastReportAt
	}

	r.UpdatedAt = time.Now().UTC()
	if err := persistRole(&r); err != nil {
		return Role{}, err
	}
	stored := r
	s.roles[stored.Name] = &stored
	return stored, nil
}

// Get returns a copy of the named role if present.
func (s *RoleStore) Get(name string) (Role, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	r, ok := s.roles[name]
	if !ok {
		return Role{}, false
	}
	return *r, true
}

// List returns copies of all roles sorted ascending by Name.
func (s *RoleStore) List() []Role {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]Role, 0, len(s.roles))
	for _, r := range s.roles {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// Bind updates the session and tab binding of an existing role and persists it.
func (s *RoleStore) Bind(name, session, tab string) (Role, error) {
	if strings.TrimSpace(session) == "" {
		return Role{}, fmt.Errorf("session must not be empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.roles[name]
	if !ok {
		return Role{}, fmt.Errorf("role %q not found", name)
	}
	updated := *existing
	updated.Session = session
	updated.Tab = tab
	updated.UpdatedAt = time.Now().UTC()

	if err := persistRole(&updated); err != nil {
		return Role{}, err
	}
	*existing = updated
	return updated, nil
}

// SetEnabled toggles the Enabled flag of an existing role and persists it.
func (s *RoleStore) SetEnabled(name string, enabled bool) (Role, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.roles[name]
	if !ok {
		return Role{}, fmt.Errorf("role %q not found", name)
	}
	updated := *existing
	updated.Enabled = enabled
	updated.UpdatedAt = time.Now().UTC()

	if err := persistRole(&updated); err != nil {
		return Role{}, err
	}
	*existing = updated
	return updated, nil
}

// Remove deletes a role from memory and removes its on-disk sidecar file.
func (s *RoleStore) Remove(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.roles[name]; !ok {
		return fmt.Errorf("role %q not found", name)
	}
	path := rolePath(name)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("role remove %s: %w", path, err)
	}
	delete(s.roles, name)
	return nil
}

// RecordKnockResult locks the store, invokes updater on the named role,
// stamps UpdatedAt, persists the result, and returns the updated copy.
func (s *RoleStore) RecordKnockResult(name string, updater func(*Role)) (Role, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.roles[name]
	if !ok {
		return Role{}, fmt.Errorf("role %q not found", name)
	}
	updated := *existing
	if updater != nil {
		updater(&updated)
	}
	updated.Name = name
	updated.UpdatedAt = time.Now().UTC()

	if err := persistRole(&updated); err != nil {
		return Role{}, err
	}
	*existing = updated
	return updated, nil
}

// ResolveReportTarget parses a role's ReportTo string into (session, tab).
// Supported formats:
//   - "ghostty-7816"            -> session="ghostty-7816", tab=""
//   - "ghostty-7816:id=t_001"   -> session="ghostty-7816", tab="id=t_001"
//   - "role:<other_role_name>"  -> resolved from store's Session and Tab
func ResolveReportTarget(raw string, store *RoleStore) (string, string, error) {
	target := strings.TrimSpace(raw)
	if target == "" {
		return "", "", fmt.Errorf("report_to is empty")
	}
	if strings.HasPrefix(target, "role:") {
		otherName := strings.TrimSpace(strings.TrimPrefix(target, "role:"))
		if otherName == "" {
			return "", "", fmt.Errorf("invalid report_to %q: empty role name", raw)
		}
		if store == nil {
			return "", "", fmt.Errorf("cannot resolve %q: role store unavailable", raw)
		}
		other, ok := store.Get(otherName)
		if !ok {
			return "", "", fmt.Errorf("report_to role %q not found", otherName)
		}
		if strings.TrimSpace(other.Session) == "" {
			return "", "", fmt.Errorf("report_to role %q is not bound to a session", otherName)
		}
		return strings.TrimSpace(other.Session), strings.TrimSpace(other.Tab), nil
	}
	if idx := strings.IndexByte(target, ':'); idx >= 0 {
		sess := strings.TrimSpace(target[:idx])
		tab := strings.TrimSpace(target[idx+1:])
		if sess == "" {
			return "", "", fmt.Errorf("invalid report_to %q: empty session", raw)
		}
		return sess, tab, nil
	}
	return target, "", nil
}

// RecordReport stamps LastReportAt on the named role and persists it.
func (s *RoleStore) RecordReport(name string, at time.Time) (Role, error) {
	return s.RecordKnockResult(name, func(r *Role) {
		r.LastReportAt = at.UTC()
	})
}
