package cmd

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/YuujiKamura/deckpilot/daemon"
)

// Role dispatches `deckpilot role <subcommand> ...`.
func Role(args []string) {
	if len(args) == 0 {
		printRoleHelp()
		return
	}
	var err error
	switch args[0] {
	case "set":
		err = roleSet(args[1:])
	case "list", "ls":
		err = roleList(args[1:])
	case "show", "get":
		err = roleShow(args[1:])
	case "bind":
		err = roleBind(args[1:])
	case "pause":
		err = rolePause(args[1:])
	case "resume":
		err = roleResume(args[1:])
	case "remove", "rm":
		err = roleRemove(args[1:])
	case "knock":
		err = roleKnock(args[1:])
	case "start":
		err = roleStart(args[1:])
	case "report":
		err = roleReport(args[1:])
	case "help", "-h", "--help":
		printRoleHelp()
		return
	default:
		err = fmt.Errorf("unknown subcommand %q (run 'deckpilot role help')", args[0])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "role:", err)
		os.Exit(1)
	}
}

func printRoleHelp() {
	fmt.Print(`Usage: deckpilot role <subcommand> [options]

Subcommands:
  set <name> [flags]       Create or update a role
      --session <S>        Bind to session name
      --tab <T>            Bind to tab selector (index or id=...)
      --interval <DUR>     Periodic knock interval (e.g. 30m, 1h, 7d, 0 for manual)
      --gate <CMD>         Shell command that must exit 0 before knocking
      --gate-timeout <DUR> Timeout for gate command (e.g. 15s, 1m)
      --prompt <MSG>       Knock prompt text (supports {{gate_output}})
      --max-knocks <N>     Max knocks before recycle_needed hint (0 = unlimited)
      --cwd <DIR>          Working directory for gate command / role metadata
      --agent <CMD>        Agent profile or command (e.g. agy, claude, codex, gemini)
      --model <MODEL>      Model override for the role agent (e.g. gemini-4-neon-low, sonnet)
      --color <COLOR>      Role accent color on Ghostty tab/pane (green, amber, blue, purple, red, teal, #RRGGBB, clear)
      --label <TEXT>       Display label for tab title / Claude session name (e.g. "規制図作成", "指揮官・スキル整理")
      --system-prompt-file <PATH>
                           Markdown file injected into agent system prompt on role start (default: ~/.deckpilot/roles/<name>.system.md)
      --report-to <DEST>   Report destination on stop/completion (session, session:tab, or role:<name>)
      --desc <TEXT>        Human-readable description
      --paused             Create/update role in paused state (default: enabled)
      --json               Output saved role as JSON
  list [--json]            List all configured roles
  show <name> [--json]     Show detailed state of a role
  bind <name> --session <S> [--tab <T>] [--json]
                           Rebind a role to a session/tab
  start <name> [--into <S>] [--new-tab] [--agent <A>] [--model <M>]
                           Launch the role's configured agent/model in its bound tab (or a new tab)
  report [name] <msg...>   Push a completion/status report to the role's --report-to target (uses $DECKPILOT_ROLE if omitted)
  pause <name>             Pause periodic knocks for a role
  resume <name>            Resume periodic knocks for a role
  remove <name>            Remove a role
  knock <name> [--force] [--json]
                           Evaluate and knock a role immediately
  help                     Show this help message
`)
}

// parseRoleDuration parses a duration string into whole seconds.
// Supports "0", Go durations ("30s", "15m", "2h"), and day suffix ("7d").
func parseRoleDuration(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("duration must not be empty")
	}
	if s == "0" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		numStr := strings.TrimSuffix(s, "d")
		days, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(days) || math.IsInf(days, 0) {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		if days < 0 {
			return 0, fmt.Errorf("duration must not be negative: %q", s)
		}
		sec := int(math.Round(days * 86400))
		if days > 0 && sec == 0 {
			return 0, fmt.Errorf("duration must be 0 or at least 1s: %q", s)
		}
		return sec, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", s, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("duration must not be negative: %q", s)
	}
	if d > 0 && d < time.Second {
		return 0, fmt.Errorf("duration must be 0 or at least 1s: %q", s)
	}
	return int(d / time.Second), nil
}

func formatRoleDuration(sec int) string {
	if sec <= 0 {
		return "manual"
	}
	if sec%86400 == 0 {
		return fmt.Sprintf("%dd", sec/86400)
	}
	if sec%3600 == 0 {
		return fmt.Sprintf("%dh", sec/3600)
	}
	if sec%60 == 0 {
		return fmt.Sprintf("%dm", sec/60)
	}
	return (time.Duration(sec) * time.Second).String()
}

// parseRoleSetArgs parses arguments for `deckpilot role set <name> [flags]`.
func parseRoleSetArgs(args []string) (daemon.Role, bool, error) {
	role := daemon.Role{
		Enabled: true,
	}
	asJSON := false
	nameSet := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			if nameSet {
				return daemon.Role{}, false, fmt.Errorf("unexpected extra argument %q", arg)
			}
			role.Name = arg
			nameSet = true
			continue
		}

		flagName := arg
		flagVal := ""
		hasInline := false
		if eq := strings.IndexByte(arg, '='); eq != -1 {
			flagName = arg[:eq]
			flagVal = arg[eq+1:]
			hasInline = true
		}

		nextVal := func() (string, error) {
			if hasInline {
				return flagVal, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s requires a value", flagName)
			}
			i++
			return args[i], nil
		}

		switch flagName {
		case "--session":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.Session = v
		case "--tab":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.Tab = v
		case "--interval":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			sec, err := parseRoleDuration(v)
			if err != nil {
				return daemon.Role{}, false, fmt.Errorf("--interval: %w", err)
			}
			role.IntervalSec = sec
		case "--gate":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.GateCmd = v
		case "--gate-timeout":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			sec, err := parseRoleDuration(v)
			if err != nil {
				return daemon.Role{}, false, fmt.Errorf("--gate-timeout: %w", err)
			}
			role.GateTimeoutSec = sec
		case "--prompt":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.KnockPrompt = v
		case "--max-knocks":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return daemon.Role{}, false, fmt.Errorf("--max-knocks must be a non-negative integer, got %q", v)
			}
			role.MaxKnocks = n
		case "--cwd":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.WorkDir = v
		case "--agent":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.AgentCmd = v
		case "--model":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.Model = v
		case "--color":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.Color = v
		case "--label":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.Label = v
		case "--system-prompt-file":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.SystemPromptFile = v
		case "--report-to":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.ReportTo = v
		case "--desc":
			v, err := nextVal()
			if err != nil {
				return daemon.Role{}, false, err
			}
			role.Description = v
		case "--paused":
			if hasInline {
				b, err := strconv.ParseBool(flagVal)
				if err != nil {
					return daemon.Role{}, false, fmt.Errorf("--paused: %w", err)
				}
				role.Enabled = !b
			} else {
				role.Enabled = false
			}
		case "--json":
			if hasInline {
				b, err := strconv.ParseBool(flagVal)
				if err != nil {
					return daemon.Role{}, false, fmt.Errorf("--json: %w", err)
				}
				asJSON = b
			} else {
				asJSON = true
			}
		default:
			return daemon.Role{}, false, fmt.Errorf("unknown flag %q", flagName)
		}
	}

	if !nameSet {
		return daemon.Role{}, false, fmt.Errorf("usage: deckpilot role set <name> [flags]")
	}
	if err := daemon.ValidateRoleName(role.Name); err != nil {
		return daemon.Role{}, false, err
	}
	return role, asJSON, nil
}

func roleSet(args []string) error {
	role, asJSON, err := parseRoleSetArgs(args)
	if err != nil {
		return err
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	saved, err := daemon.DaemonRoleSet(role)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(saved)
	}
	state := "enabled"
	if !saved.Enabled {
		state = "paused"
	}
	fmt.Printf("role %q saved (%s, interval=%s, session=%s)\n",
		saved.Name, state, formatRoleDuration(saved.IntervalSec), dashIfEmpty(saved.Session))
	return nil
}

func roleList(args []string) error {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		} else {
			return fmt.Errorf("usage: deckpilot role list [--json]")
		}
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	roles, err := daemon.DaemonRoleList()
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(roles)
	}
	if len(roles) == 0 {
		fmt.Println("no roles configured")
		return nil
	}
	fmt.Printf("%-20s %-8s %-18s %-10s %-8s %-15s %s\n",
		"NAME", "ENABLED", "SESSION", "INTERVAL", "KNOCKS", "LAST_STATUS", "GATE")
	for _, r := range roles {
		enabled := "yes"
		if !r.Enabled {
			enabled = "paused"
		}
		sess := dashIfEmpty(r.Session)
		if r.Session != "" && r.Tab != "" {
			sess = r.Session + ":" + r.Tab
		}
		knocks := fmt.Sprintf("%d", r.KnockCount)
		if r.MaxKnocks > 0 {
			knocks = fmt.Sprintf("%d/%d", r.KnockCount, r.MaxKnocks)
		}
		gate := dashIfEmpty(truncateDisplay(r.GateCmd, 40))
		fmt.Printf("%-20s %-8s %-18s %-10s %-8s %-15s %s\n",
			r.Name, enabled, sess, formatRoleDuration(r.IntervalSec), knocks, dashIfEmpty(r.LastKnockStatus), gate)
	}
	return nil
}

func roleShow(args []string) error {
	name := ""
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		} else if !strings.HasPrefix(a, "-") && name == "" {
			name = a
		} else {
			return fmt.Errorf("usage: deckpilot role show <name> [--json]")
		}
	}
	if name == "" {
		return fmt.Errorf("usage: deckpilot role show <name> [--json]")
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	role, err := daemon.DaemonRoleGet(name)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(role)
	}
	fmt.Printf("Name:              %s\n", role.Name)
	if role.Label != "" {
		fmt.Printf("Label:             %s\n", role.Label)
	}
	if role.Description != "" {
		fmt.Printf("Description:       %s\n", role.Description)
	}
	if role.SystemPromptFile != "" {
		fmt.Printf("SystemPromptFile:  %s\n", role.SystemPromptFile)
	}
	fmt.Printf("Enabled:           %v\n", role.Enabled)
	fmt.Printf("Session:           %s\n", dashIfEmpty(role.Session))
	if role.Tab != "" {
		fmt.Printf("Tab:               %s\n", role.Tab)
	}
	if role.WorkDir != "" {
		fmt.Printf("WorkDir:           %s\n", role.WorkDir)
	}
	if role.AgentCmd != "" {
		fmt.Printf("AgentCmd:          %s\n", role.AgentCmd)
	}
	if role.Model != "" {
		fmt.Printf("Model:             %s\n", role.Model)
	}
	if role.Color != "" {
		fmt.Printf("Color:             %s\n", role.Color)
	}
	if role.ReportTo != "" {
		fmt.Printf("ReportTo:          %s\n", role.ReportTo)
	}
	if !role.LastReportAt.IsZero() {
		fmt.Printf("LastReportAt:      %s\n", role.LastReportAt.Format(time.RFC3339))
	}
	fmt.Printf("Interval:          %s\n", formatRoleDuration(role.IntervalSec))
	if role.MaxKnocks > 0 {
		fmt.Printf("Knocks:            %d / %d\n", role.KnockCount, role.MaxKnocks)
	} else {
		fmt.Printf("Knocks:            %d\n", role.KnockCount)
	}
	if role.KnockPrompt != "" {
		fmt.Printf("KnockPrompt:       %s\n", role.KnockPrompt)
	}
	if role.GateCmd != "" {
		fmt.Printf("GateCmd:           %s\n", role.GateCmd)
		if role.GateTimeoutSec > 0 {
			fmt.Printf("GateTimeout:       %s\n", formatRoleDuration(role.GateTimeoutSec))
		}
	}
	if !role.LastKnockAt.IsZero() {
		fmt.Printf("LastKnockAt:       %s\n", role.LastKnockAt.Format(time.RFC3339))
	}
	if role.LastKnockStatus != "" {
		fmt.Printf("LastKnockStatus:   %s\n", role.LastKnockStatus)
	}
	if !role.LastGateAt.IsZero() {
		fmt.Printf("LastGateAt:        %s\n", role.LastGateAt.Format(time.RFC3339))
	}
	if role.LastGateStatus != "" {
		fmt.Printf("LastGateStatus:    %s\n", role.LastGateStatus)
	}
	if role.LastGateOutput != "" {
		fmt.Printf("LastGateOutput:    %s\n", role.LastGateOutput)
	}
	if !role.UpdatedAt.IsZero() {
		fmt.Printf("UpdatedAt:         %s\n", role.UpdatedAt.Format(time.RFC3339))
	}
	return nil
}

func roleBind(args []string) error {
	name := ""
	session := ""
	tab := ""
	asJSON := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			if name != "" {
				return fmt.Errorf("unexpected extra argument %q", arg)
			}
			name = arg
			continue
		}
		flagName := arg
		flagVal := ""
		hasInline := false
		if eq := strings.IndexByte(arg, '='); eq != -1 {
			flagName = arg[:eq]
			flagVal = arg[eq+1:]
			hasInline = true
		}
		nextVal := func() (string, error) {
			if hasInline {
				return flagVal, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s requires a value", flagName)
			}
			i++
			return args[i], nil
		}
		switch flagName {
		case "--session":
			v, err := nextVal()
			if err != nil {
				return err
			}
			session = v
		case "--tab":
			v, err := nextVal()
			if err != nil {
				return err
			}
			tab = v
		case "--json":
			asJSON = true
		default:
			return fmt.Errorf("unknown flag %q", flagName)
		}
	}
	if name == "" || session == "" {
		return fmt.Errorf("usage: deckpilot role bind <name> --session <S> [--tab <T>] [--json]")
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	updated, err := daemon.DaemonRoleBind(name, session, tab)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(updated)
	}
	target := updated.Session
	if updated.Tab != "" {
		target += ":" + updated.Tab
	}
	fmt.Printf("role %q bound to %s\n", updated.Name, target)
	return nil
}

func rolePause(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: deckpilot role pause <name>")
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	updated, err := daemon.DaemonRolePause(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("role %q paused\n", updated.Name)
	return nil
}

func roleResume(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: deckpilot role resume <name>")
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	updated, err := daemon.DaemonRoleResume(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("role %q resumed\n", updated.Name)
	return nil
}

func roleRemove(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: deckpilot role remove <name>")
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	if err := daemon.DaemonRoleRemove(args[0]); err != nil {
		return err
	}
	fmt.Printf("role %q removed\n", args[0])
	return nil
}

func roleKnock(args []string) error {
	name := ""
	force := false
	asJSON := false
	for _, a := range args {
		switch a {
		case "--force", "-f":
			force = true
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") || name != "" {
				return fmt.Errorf("usage: deckpilot role knock <name> [--force] [--json]")
			}
			name = a
		}
	}
	if name == "" {
		return fmt.Errorf("usage: deckpilot role knock <name> [--force] [--json]")
	}
	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	outcome, err := daemon.DaemonRoleKnock(name, force)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(outcome)
	}
	fmt.Printf("role %q knock: %s", outcome.Role, outcome.Status)
	if outcome.GateStatus != "" {
		fmt.Printf(" (gate=%s)", outcome.GateStatus)
	}
	if outcome.RecycleHint {
		fmt.Printf(" [recycle recommended]")
	}
	if outcome.Detail != "" {
		fmt.Printf(" - %s", outcome.Detail)
	}
	fmt.Println()
	if outcome.GateOutput != "" {
		fmt.Printf("  gate output: %s\n", outcome.GateOutput)
	}
	return nil
}

// buildRoleAgentCommand resolves a role's agent name/command and optional
// model override into an AgentDef and runnable shell command string.
func buildRoleAgentCommand(agentName, model string) (AgentDef, string, error) {
	agentName = strings.TrimSpace(agentName)
	model = strings.TrimSpace(model)
	if agentName == "" {
		return AgentDef{}, "", fmt.Errorf("role has no --agent configured (e.g. agy, claude, codex, gemini)")
	}

	var def AgentDef
	var ok bool
	if builtin, found := agents[agentName]; found {
		def = builtin
		def.Args = append([]string(nil), builtin.Args...)
		ok = true
	} else if profiles, err := loadAgentProfiles(); err == nil {
		if learned, found := profiles[agentName]; found {
			def = learned
			def.Args = append([]string(nil), learned.Args...)
			ok = true
		}
	}
	if !ok {
		def, ok = genericAgent(agentName)
		if !ok {
			return AgentDef{}, "", fmt.Errorf("invalid agent command %q", agentName)
		}
	}

	if model != "" {
		replaced := false
		for i := 0; i < len(def.Args); i++ {
			if def.Args[i] == "--model" && i+1 < len(def.Args) {
				def.Args[i+1] = model
				replaced = true
				break
			}
			if strings.HasPrefix(def.Args[i], "--model=") {
				def.Args[i] = "--model=" + model
				replaced = true
				break
			}
		}
		if !replaced {
			def.Args = append(def.Args, "--model", model)
		}
	}

	cmdLine := def.Cmd
	if len(def.Args) > 0 {
		cmdLine = fmt.Sprintf("%s %s", def.Cmd, quoteShellArgs(def.Args))
	}
	return def, cmdLine, nil
}

// applyRoleIdentityToAgent injects persistent role identity flags into a
// resolved AgentDef for role start.
// - claude: appends --append-system-prompt-file <promptFile> and -n <displayName>
// - agy:    appends -i <bootstrap prompt> referencing promptFile
// - codex:  appends positional <bootstrap prompt> referencing promptFile
func applyRoleIdentityToAgent(def AgentDef, displayName, promptFile string) (AgentDef, string) {
	hasFlag := func(names ...string) bool {
		for _, a := range def.Args {
			for _, n := range names {
				if a == n || strings.HasPrefix(a, n+"=") {
					return true
				}
			}
		}
		return false
	}

	baseCmd := strings.ToLower(strings.TrimSuffix(def.Cmd, ".exe"))
	switch baseCmd {
	case "claude":
		if promptFile != "" && !hasFlag("--append-system-prompt-file", "--system-prompt-file") {
			def.Args = append(def.Args, "--append-system-prompt-file", promptFile)
		}
		if displayName != "" && !hasFlag("-n", "--name") {
			def.Args = append(def.Args, "-n", displayName)
		}
	case "agy":
		if promptFile != "" && !hasFlag("-i", "--prompt-interactive", "-p", "--print", "--prompt") {
			boot := fmt.Sprintf("まず %s を読み、このセッション全体でそのロール定義に従って行動してください。読み込み後、役割と現在の状況を一言で確認して待機してください。", promptFile)
			def.Args = append(def.Args, "-i", boot)
		}
	case "codex":
		if promptFile != "" {
			boot := fmt.Sprintf("まず %s を読み、このセッション全体でそのロール定義に従って行動してください。", promptFile)
			def.Args = append(def.Args, boot)
		}
	}

	cmdLine := def.Cmd
	if len(def.Args) > 0 {
		cmdLine = fmt.Sprintf("%s %s", def.Cmd, quoteShellArgs(def.Args))
	}
	return def, cmdLine
}

func roleStart(args []string) error {
	name := ""
	intoSession := ""
	newTab := false
	agentOverride := ""
	modelOverride := ""

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			if name != "" {
				return fmt.Errorf("unexpected argument %q", arg)
			}
			name = arg
			continue
		}
		switch arg {
		case "--into":
			if i+1 >= len(args) {
				return fmt.Errorf("--into requires a session name")
			}
			i++
			intoSession = args[i]
		case "--new-tab":
			newTab = true
		case "--agent":
			if i+1 >= len(args) {
				return fmt.Errorf("--agent requires a value")
			}
			i++
			agentOverride = args[i]
		case "--model":
			if i+1 >= len(args) {
				return fmt.Errorf("--model requires a value")
			}
			i++
			modelOverride = args[i]
		default:
			return fmt.Errorf("unknown flag %q", arg)
		}
	}
	if name == "" {
		return fmt.Errorf("usage: deckpilot role start <name> [--into <session>] [--new-tab] [--agent <A>] [--model <M>]")
	}

	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	role, err := daemon.DaemonRoleGet(name)
	if err != nil {
		return err
	}

	agentName := role.AgentCmd
	if agentOverride != "" {
		agentName = agentOverride
	}
	modelName := role.Model
	if modelOverride != "" {
		modelName = modelOverride
	}
	agentDef, _, err := buildRoleAgentCommand(agentName, modelName)
	if err != nil {
		return err
	}
	displayName := strings.TrimSpace(role.Label)
	if displayName == "" {
		displayName = role.Name
	}
	promptFile, err := daemon.EnsureRoleSystemPromptFile(role)
	if err != nil {
		return fmt.Errorf("prepare system prompt for role %q: %w", name, err)
	}
	_, agentCmdLine := applyRoleIdentityToAgent(agentDef, displayName, promptFile)

	targetSession := role.Session
	targetTab := role.Tab
	if intoSession != "" {
		targetSession = intoSession
		newTab = true
	}
	if targetSession == "" {
		return fmt.Errorf("role %q is not bound to a session; pass --into <session> or run 'deckpilot role bind'", name)
	}

	if newTab {
		out, err := daemon.DaemonTab(targetSession, "new-safe", "")
		if err != nil {
			return fmt.Errorf("create tab in %s: %w", targetSession, err)
		}
		fields := strings.SplitN(out, "|", 2)
		if len(fields) != 2 || fields[1] == "" {
			return fmt.Errorf("invalid new tab response: %s", out)
		}
		targetTab = "id=" + fields[1]
		if _, err := daemon.DaemonRoleBind(name, targetSession, targetTab); err != nil {
			return fmt.Errorf("bind role %q to %s:%s: %w", name, targetSession, targetTab, err)
		}
		time.Sleep(1500 * time.Millisecond)
	}

	// Build shell command: set window/tab title, expose role env vars so the
	// agent always knows its role & report_to destination, cd into WorkDir, launch agent.
	var parts []string
	if strings.TrimSpace(role.Label) != "" {
		parts = append(parts, fmt.Sprintf("title %s", strings.TrimSpace(role.Label)))
	} else {
		parts = append(parts, fmt.Sprintf("title [role: %s]", role.Name))
	}
	parts = append(parts, fmt.Sprintf("set DECKPILOT_ROLE=%s", role.Name))
	if strings.TrimSpace(role.Label) != "" {
		parts = append(parts, fmt.Sprintf("set DECKPILOT_ROLE_LABEL=%s", strings.TrimSpace(role.Label)))
	}
	if promptFile != "" {
		parts = append(parts, fmt.Sprintf("set DECKPILOT_ROLE_PROMPT_FILE=%s", promptFile))
	}
	if role.ReportTo != "" {
		parts = append(parts, fmt.Sprintf("set DECKPILOT_REPORT_TO=%s", role.ReportTo))
	}
	if role.WorkDir != "" {
		parts = append(parts, fmt.Sprintf("cd /d %s", quoteShellArg(role.WorkDir)))
	}
	parts = append(parts, agentCmdLine)
	fullCmd := strings.Join(parts, " && ")

	caller := strconv.Itoa(os.Getppid())
	var sendResp string
	if targetTab != "" {
		sendResp, err = daemon.DaemonSendTab(targetSession, fullCmd, caller, targetTab)
	} else {
		sendResp, err = daemon.DaemonSend(targetSession, fullCmd, caller)
	}
	if err != nil {
		return fmt.Errorf("start role %q in %s: %w", name, targetSession, err)
	}
	target := targetSession
	if targetTab != "" {
		target += ":" + targetTab
	}
	fmt.Printf("role %q started in %s: %s (%s)\n", role.Name, target, agentCmdLine, sendResp)
	return nil
}

func roleReport(args []string) error {
	roleName := ""
	var msgParts []string

	for i := 0; i < len(args); i++ {
		if args[i] == "--role" && i+1 < len(args) {
			i++
			roleName = strings.TrimSpace(args[i])
			continue
		}
		if strings.HasPrefix(args[i], "--role=") {
			roleName = strings.TrimSpace(strings.TrimPrefix(args[i], "--role="))
			continue
		}
		msgParts = append(msgParts, args[i])
	}

	if roleName == "" {
		envRole := strings.TrimSpace(os.Getenv("DECKPILOT_ROLE"))
		if envRole != "" {
			// If first token explicitly repeats envRole and more tokens follow, drop the duplicate role name.
			if len(msgParts) >= 2 && msgParts[0] == envRole {
				roleName = envRole
				msgParts = msgParts[1:]
			} else {
				roleName = envRole
			}
		} else if len(msgParts) >= 1 && daemon.ValidateRoleName(msgParts[0]) == nil {
			roleName = msgParts[0]
			msgParts = msgParts[1:]
		}
	}
	if roleName == "" {
		return fmt.Errorf("usage: deckpilot role report [name] <message...> (or set DECKPILOT_ROLE)")
	}
	message := strings.TrimSpace(strings.Join(msgParts, " "))
	if message == "" {
		message = "完了・待機中"
	}

	if err := daemon.EnsureRunning(); err != nil {
		return err
	}
	dest, err := daemon.DaemonRoleReport(roleName, message)
	if err != nil {
		return err
	}
	fmt.Printf("role %q reported to %s\n", roleName, dest)
	return nil
}

func printJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	fmt.Println(string(raw))
	return nil
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func truncateDisplay(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
