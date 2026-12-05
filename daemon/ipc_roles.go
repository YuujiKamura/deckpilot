package daemon

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/YuujiKamura/deckpilot/pipe"
)

// applyRoleAccent best-effort pushes the role's accent color to its bound
// Ghostty session/tab. Safe no-op if unbound, no color set, or older Ghostty.
func (d *Daemon) applyRoleAccent(r Role) {
	if r.Session == "" || r.Color == "" {
		return
	}
	pipePath, ok := d.resolvePipePath(r.Session)
	if !ok || pipePath == "" {
		return
	}
	_ = pipe.SetTabAccent(pipePath, r.Tab, r.Color)
}

// roleLabelSender is a test seam for verifying SET_TAB_LABEL pushes on ROLE SET/BIND.
var roleLabelSender = pipe.SetTabLabel

// applyRoleLabel best-effort pushes the role's short label to its bound
// Ghostty session/tab via SET_TAB_LABEL so long OSC titles do not obscure the
// role name in the tab header. Safe no-op if unbound, no label set, or older Ghostty.
func (d *Daemon) applyRoleLabel(r Role) {
	if r.Session == "" || strings.TrimSpace(r.Label) == "" {
		return
	}
	pipePath, ok := d.resolvePipePath(r.Session)
	if !ok || pipePath == "" {
		return
	}
	_ = roleLabelSender(pipePath, r.Tab, r.Label)
}

// handleRole dispatches ROLE|<subcommand>|... IPC requests.
func (d *Daemon) handleRole(parts []string) string {
	if len(parts) < 2 || parts[0] != "ROLE" {
		return "ERR|usage: ROLE|<subcommand>...\n"
	}
	if d.roles == nil {
		return "ERR|role store not initialized\n"
	}

	switch parts[1] {
	case "LIST":
		roles := d.roles.List()
		data, err := json.Marshal(roles)
		if err != nil {
			return fmt.Sprintf("ERR|json encode: %v\n", err)
		}
		return "OK|" + string(data) + "\n"

	case "GET":
		if len(parts) < 3 || parts[2] == "" {
			return "ERR|usage: ROLE|GET|<name>\n"
		}
		role, ok := d.roles.Get(parts[2])
		if !ok {
			return fmt.Sprintf("ERR|role not found: %s\n", parts[2])
		}
		data, err := json.Marshal(role)
		if err != nil {
			return fmt.Sprintf("ERR|json encode: %v\n", err)
		}
		return "OK|" + string(data) + "\n"

	case "SET":
		if len(parts) < 3 || parts[2] == "" {
			return "ERR|usage: ROLE|SET|<base64_json>\n"
		}
		raw, err := base64.StdEncoding.DecodeString(parts[2])
		if err != nil {
			return fmt.Sprintf("ERR|bad base64: %v\n", err)
		}
		var role Role
		if err := json.Unmarshal(raw, &role); err != nil {
			return fmt.Sprintf("ERR|json decode: %v\n", err)
		}
		saved, err := d.roles.Upsert(role)
		if err != nil {
			return fmt.Sprintf("ERR|%s\n", sanitizeErr(err))
		}
		d.applyRoleAccent(saved)
		d.applyRoleLabel(saved)
		data, err := json.Marshal(saved)
		if err != nil {
			return fmt.Sprintf("ERR|json encode: %v\n", err)
		}
		return "OK|" + string(data) + "\n"

	case "BIND":
		if len(parts) < 4 || parts[2] == "" || parts[3] == "" {
			return "ERR|usage: ROLE|BIND|<name>|<base64_json>\n"
		}
		raw, err := base64.StdEncoding.DecodeString(parts[3])
		if err != nil {
			return fmt.Sprintf("ERR|bad base64: %v\n", err)
		}
		var req struct {
			Session string `json:"session"`
			Tab     string `json:"tab"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Sprintf("ERR|json decode: %v\n", err)
		}
		updated, err := d.roles.Bind(parts[2], req.Session, req.Tab)
		if err != nil {
			return fmt.Sprintf("ERR|%s\n", sanitizeErr(err))
		}
		d.applyRoleAccent(updated)
		d.applyRoleLabel(updated)
		data, err := json.Marshal(updated)
		if err != nil {
			return fmt.Sprintf("ERR|json encode: %v\n", err)
		}
		return "OK|" + string(data) + "\n"

	case "PAUSE":
		if len(parts) < 3 || parts[2] == "" {
			return "ERR|usage: ROLE|PAUSE|<name>\n"
		}
		updated, err := d.roles.SetEnabled(parts[2], false)
		if err != nil {
			return fmt.Sprintf("ERR|%s\n", sanitizeErr(err))
		}
		data, err := json.Marshal(updated)
		if err != nil {
			return fmt.Sprintf("ERR|json encode: %v\n", err)
		}
		return "OK|" + string(data) + "\n"

	case "RESUME":
		if len(parts) < 3 || parts[2] == "" {
			return "ERR|usage: ROLE|RESUME|<name>\n"
		}
		updated, err := d.roles.SetEnabled(parts[2], true)
		if err != nil {
			return fmt.Sprintf("ERR|%s\n", sanitizeErr(err))
		}
		data, err := json.Marshal(updated)
		if err != nil {
			return fmt.Sprintf("ERR|json encode: %v\n", err)
		}
		return "OK|" + string(data) + "\n"

	case "REMOVE":
		if len(parts) < 3 || parts[2] == "" {
			return "ERR|usage: ROLE|REMOVE|<name>\n"
		}
		if err := d.roles.Remove(parts[2]); err != nil {
			return fmt.Sprintf("ERR|%s\n", sanitizeErr(err))
		}
		return fmt.Sprintf("OK|removed|%s\n", parts[2])

	case "KNOCK":
		if len(parts) < 3 || parts[2] == "" {
			return "ERR|usage: ROLE|KNOCK|<name>[|<force>]\n"
		}
		force := len(parts) >= 4 && (parts[3] == "1" || parts[3] == "true")
		outcome := d.KnockRole(parts[2], force)
		data, err := json.Marshal(outcome)
		if err != nil {
			return fmt.Sprintf("ERR|json encode: %v\n", err)
		}
		return "OK|" + string(data) + "\n"

	case "REPORT":
		if len(parts) < 4 || parts[2] == "" || parts[3] == "" {
			return "ERR|usage: ROLE|REPORT|<name>|<base64_message>\n"
		}
		raw, err := base64.StdEncoding.DecodeString(parts[3])
		if err != nil {
			return fmt.Sprintf("ERR|bad base64: %v\n", err)
		}
		target, err := d.ReportRole(parts[2], string(raw))
		if err != nil {
			return fmt.Sprintf("ERR|%s\n", sanitizeErr(err))
		}
		return fmt.Sprintf("OK|reported|%s\n", target)

	default:
		return fmt.Sprintf("ERR|unknown role subcommand: %s\n", parts[1])
	}
}

func dialRoleOK(req string) (string, error) {
	resp, err := dialDaemon(req)
	if err != nil {
		return "", err
	}
	resp = strings.TrimSpace(resp)
	if strings.HasPrefix(resp, "ERR|") {
		return "", errFromResponse(strings.TrimPrefix(resp, "ERR|"))
	}
	if !strings.HasPrefix(resp, "OK|") {
		return "", fmt.Errorf("unexpected role response: %q", resp)
	}
	return strings.TrimPrefix(resp, "OK|"), nil
}

// DaemonRoleList returns all configured roles from the daemon.
func DaemonRoleList() ([]Role, error) {
	body, err := dialRoleOK("ROLE|LIST")
	if err != nil {
		return nil, err
	}
	var roles []Role
	if err := json.Unmarshal([]byte(body), &roles); err != nil {
		return nil, fmt.Errorf("json unmarshal: %w", err)
	}
	return roles, nil
}

// DaemonRoleGet retrieves a single role by name from the daemon.
func DaemonRoleGet(name string) (Role, error) {
	if strings.ContainsAny(name, "|\r\n") {
		return Role{}, fmt.Errorf("invalid role name %q", name)
	}
	body, err := dialRoleOK(fmt.Sprintf("ROLE|GET|%s", name))
	if err != nil {
		return Role{}, err
	}
	var role Role
	if err := json.Unmarshal([]byte(body), &role); err != nil {
		return Role{}, fmt.Errorf("json unmarshal: %w", err)
	}
	return role, nil
}

// DaemonRoleSet creates or updates a role via daemon IPC.
func DaemonRoleSet(role Role) (Role, error) {
	raw, err := json.Marshal(role)
	if err != nil {
		return Role{}, fmt.Errorf("json marshal: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	body, err := dialRoleOK(fmt.Sprintf("ROLE|SET|%s", encoded))
	if err != nil {
		return Role{}, err
	}
	var saved Role
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		return Role{}, fmt.Errorf("json unmarshal: %w", err)
	}
	return saved, nil
}

// DaemonRoleBind updates a role's session and tab binding via daemon IPC.
func DaemonRoleBind(name, session, tab string) (Role, error) {
	if strings.ContainsAny(name, "|\r\n") {
		return Role{}, fmt.Errorf("invalid role name %q", name)
	}
	payload := struct {
		Session string `json:"session"`
		Tab     string `json:"tab"`
	}{
		Session: session,
		Tab:     tab,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Role{}, fmt.Errorf("json marshal: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	body, err := dialRoleOK(fmt.Sprintf("ROLE|BIND|%s|%s", name, encoded))
	if err != nil {
		return Role{}, err
	}
	var updated Role
	if err := json.Unmarshal([]byte(body), &updated); err != nil {
		return Role{}, fmt.Errorf("json unmarshal: %w", err)
	}
	return updated, nil
}

// DaemonRolePause disables periodic knocks for the named role.
func DaemonRolePause(name string) (Role, error) {
	if strings.ContainsAny(name, "|\r\n") {
		return Role{}, fmt.Errorf("invalid role name %q", name)
	}
	body, err := dialRoleOK(fmt.Sprintf("ROLE|PAUSE|%s", name))
	if err != nil {
		return Role{}, err
	}
	var updated Role
	if err := json.Unmarshal([]byte(body), &updated); err != nil {
		return Role{}, fmt.Errorf("json unmarshal: %w", err)
	}
	return updated, nil
}

// DaemonRoleResume enables periodic knocks for the named role.
func DaemonRoleResume(name string) (Role, error) {
	if strings.ContainsAny(name, "|\r\n") {
		return Role{}, fmt.Errorf("invalid role name %q", name)
	}
	body, err := dialRoleOK(fmt.Sprintf("ROLE|RESUME|%s", name))
	if err != nil {
		return Role{}, err
	}
	var updated Role
	if err := json.Unmarshal([]byte(body), &updated); err != nil {
		return Role{}, fmt.Errorf("json unmarshal: %w", err)
	}
	return updated, nil
}

// DaemonRoleRemove deletes the named role via daemon IPC.
func DaemonRoleRemove(name string) error {
	if strings.ContainsAny(name, "|\r\n") {
		return fmt.Errorf("invalid role name %q", name)
	}
	body, err := dialRoleOK(fmt.Sprintf("ROLE|REMOVE|%s", name))
	if err != nil {
		return err
	}
	if !strings.HasPrefix(body, "removed|") {
		return fmt.Errorf("unexpected remove response: %q", body)
	}
	return nil
}

// DaemonRoleKnock triggers a knock evaluation for the named role via daemon IPC.
func DaemonRoleKnock(name string, force bool) (KnockOutcome, error) {
	if strings.ContainsAny(name, "|\r\n") {
		return KnockOutcome{}, fmt.Errorf("invalid role name %q", name)
	}
	req := fmt.Sprintf("ROLE|KNOCK|%s", name)
	if force {
		req += "|1"
	}
	body, err := dialRoleOK(req)
	if err != nil {
		return KnockOutcome{}, err
	}
	var outcome KnockOutcome
	if err := json.Unmarshal([]byte(body), &outcome); err != nil {
		return KnockOutcome{}, fmt.Errorf("json unmarshal: %w", err)
	}
	return outcome, nil
}

const roleReportDedupWindow = 15 * time.Second

func roleContentSig(n BufferNotification) string {
	// Normalize content by trimming whitespace per line and ignoring transient
	// prompt/status lines so cursor blink or spinner repaint does not re-trigger.
	lines := strings.Split(n.Content, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "> ") || strings.HasPrefix(t, "? for shortcuts") || strings.HasPrefix(t, "──") {
			continue
		}
		cleaned = append(cleaned, t)
	}
	if len(cleaned) == 0 {
		return n.Hash
	}
	// Hash up to the last 20 substantive lines.
	if len(cleaned) > 20 {
		cleaned = cleaned[len(cleaned)-20:]
	}
	sum := sha256.Sum256([]byte(strings.Join(cleaned, "\n")))
	return hex.EncodeToString(sum[:8])
}

// ReportRole explicitly pushes a summary message from the named role to its
// configured ReportTo target and records LastReportAt to suppress duplicate
// idle-fallback notifications for the same turn.
func (d *Daemon) ReportRole(name, message string) (string, error) {
	if d.roles == nil {
		return "", fmt.Errorf("role store not initialized")
	}
	role, ok := d.roles.Get(name)
	if !ok {
		return "", fmt.Errorf("role %q not found", name)
	}
	if strings.TrimSpace(role.ReportTo) == "" {
		return "", fmt.Errorf("role %q has no --report-to configured", name)
	}
	targetSess, targetTab, err := ResolveReportTarget(role.ReportTo, d.roles)
	if err != nil {
		return "", err
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "完了・待機中"
	}
	src := role.Session
	if src != "" && role.Tab != "" {
		src += ":" + role.Tab
	}
	formatted := fmt.Sprintf("[role: %s] %s", role.Name, msg)
	if src != "" {
		formatted = fmt.Sprintf("[role: %s (%s)] %s", role.Name, src, msg)
	}
	if err := d.sendKnockToTarget(targetSess, targetTab, formatted); err != nil {
		return "", err
	}
	_, _ = d.roles.RecordReport(name, time.Now())
	d.mu.Lock()
	if n, ok := d.lastNotify[role.Session]; ok && d.roleReportHash != nil {
		d.roleReportHash[name] = roleContentSig(n)
	}
	d.mu.Unlock()
	dest := targetSess
	if targetTab != "" {
		dest += ":" + targetTab
	}
	return dest, nil
}

// notifyRolesOnStatus automatically pushes a fallback notification to each
// role's ReportTo target when its bound session transitions to idle or stalled,
// unless the role already explicitly reported within roleReportDedupWindow or
// the substantive screen content has not changed since the last report.
func (d *Daemon) notifyRolesOnStatus(n BufferNotification) {
	if d.roles == nil {
		return
	}
	now := time.Now()
	sig := roleContentSig(n)
	var sessionTabs []tabInfo
	if pipePath, ok := d.resolvePipePath(n.SessionName); ok && pipePath != "" {
		if rawTabs, err := pipe.ListTabs(pipePath); err == nil {
			sessionTabs = parseTabList(rawTabs)
		}
	}
	for _, r := range d.roles.List() {
		if !r.Enabled || r.Session != n.SessionName || strings.TrimSpace(r.ReportTo) == "" {
			continue
		}
		// Watcher tracks the active tab of a window; skip inactive sibling tabs.
		if r.Tab != "" && len(sessionTabs) > 0 {
			if ti, ok := resolveTabIndex(sessionTabs, r.Tab); ok && !ti.Active {
				continue
			}
		}
		// Deduplicate cold-start settle and cursor/status flicker with identical content.
		d.mu.Lock()
		prevSig, seen := d.roleReportHash[r.Name]
		if !seen {
			if d.roleReportHash != nil {
				d.roleReportHash[r.Name] = sig
			}
			d.mu.Unlock()
			continue
		}
		if prevSig == sig {
			d.mu.Unlock()
			continue
		}
		d.roleReportHash[r.Name] = sig
		d.mu.Unlock()

		if !r.LastReportAt.IsZero() && now.Sub(r.LastReportAt) < roleReportDedupWindow {
			continue
		}
		targetSess, targetTab, err := ResolveReportTarget(r.ReportTo, d.roles)
		if err != nil {
			log.Printf("daemon: role report_to resolve failed role=%s target=%q: %v", r.Name, r.ReportTo, err)
			continue
		}
		// Prevent self-notification loop.
		if targetSess == r.Session && targetTab == r.Tab {
			continue
		}
		_, _ = d.roles.RecordReport(r.Name, now)
		src := r.Session
		showHint := fmt.Sprintf("deckpilot show %s", r.Session)
		if r.Tab != "" {
			src += ":" + r.Tab
			showHint += " --tab " + r.Tab
		}
		msg := fmt.Sprintf("[role: %s (%s)] %s — 停止を検知しました（確認: %s）", r.Name, src, n.Status, showHint)
		go func(roleName, ts, tt, body string) {
			if err := d.sendKnockToTarget(ts, tt, body); err != nil {
				log.Printf("daemon: auto role report failed role=%s target=%s:%s: %v", roleName, ts, tt, err)
			} else {
				log.Printf("daemon: auto role report sent role=%s -> %s:%s", roleName, ts, tt)
			}
		}(r.Name, targetSess, targetTab, msg)
	}
}

// DaemonRoleReport sends an explicit report message from a role to its ReportTo target.
func DaemonRoleReport(name, message string) (string, error) {
	if strings.ContainsAny(name, "|\r\n") {
		return "", fmt.Errorf("invalid role name %q", name)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(message))
	body, err := dialRoleOK(fmt.Sprintf("ROLE|REPORT|%s|%s", name, encoded))
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(body, "reported|"), nil
}
