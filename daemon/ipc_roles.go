package daemon

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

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
