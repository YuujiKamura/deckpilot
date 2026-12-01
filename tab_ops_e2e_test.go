//go:build windows && e2e

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/YuujiKamura/deckpilot/daemon"
	"github.com/YuujiKamura/deckpilot/pipe"
	"golang.org/x/sys/windows"
)

type tabOperation struct {
	op, position, selector string
}

func tabOperations(n int) []tabOperation {
	ops := []tabOperation{{op: "new"}, {op: "launch"}, {op: "send-implicit"}, {op: "send-missing"}}
	positions := []string{"first", "last", "active"}
	if n > 1 {
		positions = append(positions, "background")
	}
	if n > 2 {
		positions = append(positions, "middle")
	}
	for _, position := range positions {
		for _, op := range []string{"close", "send", "show"} {
			for _, selector := range []string{"index", "id", "display"} {
				ops = append(ops, tabOperation{op, position, selector})
			}
		}
		ops = append(ops, tabOperation{"keyboard", position, ""})
	}
	return ops
}

type tabCase struct {
	name  string
	count int
	steps []tabOperation
}

func tabCases() []tabCase {
	var cases []tabCase
	rng := rand.New(rand.NewSource(11787))
	for _, n := range []int{1, 2, 3, 4, 6} {
		for _, op := range tabOperations(n) {
			name := fmt.Sprintf("n%d-%s", n, op.op)
			if op.position != "" {
				name += "-" + op.position
			}
			if op.selector != "" {
				name += "-" + op.selector
			}
			cases = append(cases, tabCase{name, n, []tabOperation{op}})
		}
		for _, sequence := range [][]tabOperation{
			{{op: "new"}, {"close", "active", "id"}},
			{{"close", "last", "index"}, {"send", "first", "id"}},
			{{op: "launch"}, {op: "send-implicit"}, {"show", "active", "id"}},
		} {
			cases = append(cases, tabCase{fmt.Sprintf("n%d-directed-%d", n, len(cases)), n, sequence})
		}
		for i := 0; i < 12; i++ {
			count := n
			steps := make([]tabOperation, 2+i%2)
			for j := range steps {
				ops := tabOperations(count)
				steps[j] = ops[rng.Intn(len(ops))]
				switch steps[j].op {
				case "new", "launch":
					count++
				case "close":
					count = max(1, count-1)
				}
			}
			cases = append(cases, tabCase{fmt.Sprintf("n%d-seed11787-%02d", n, i), n, steps})
		}
	}
	return cases
}

type realTab struct {
	index  string
	id     string
	active bool
}

type tabRig struct {
	dir, session, path, winshot string
	ghostty                     *exec.Cmd
	tabLog                      tabLogVerifier
	stop                        func()
}

func testCommand(timeout time.Duration, exe string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, exe, args...)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := command.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (r *tabRig) cli(args ...string) (string, error) {
	return testCommand(30*time.Second, deckpilotExe, args...)
}

func (r *tabRig) tabs() ([]realTab, error) {
	raw, err := pipe.ListTabs(r.path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	header := strings.Split(strings.TrimSpace(lines[0]), "|")
	if len(header) < 3 || header[0] != "LIST_TABS" || header[1] != strconv.Itoa(len(lines)-1) || len(lines) < 2 {
		return nil, fmt.Errorf("bad LIST_TABS reply: %q", raw)
	}
	tabs := make([]realTab, 0, len(lines)-1)
	ids := map[string]bool{}
	active := 0
	for _, line := range lines[1:] {
		fields := strings.Split(strings.TrimSpace(line), "|")
		if len(fields) < 3 || fields[0] != "TAB" || fields[1] != strconv.Itoa(len(tabs)) || fields[2] == "" || ids[fields[2]] {
			return nil, fmt.Errorf("bad or duplicate LIST_TABS entry: %q", line)
		}
		ids[fields[2]] = true
		tabs = append(tabs, realTab{fields[1], fields[2], fields[1] == header[2]})
		if tabs[len(tabs)-1].active {
			active++
		}
	}
	if active != 1 {
		return nil, fmt.Errorf("LIST_TABS has %d active tabs: %q", active, raw)
	}
	return tabs, nil
}

func tabIDs(tabs []realTab) []string {
	ids := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		ids = append(ids, tab.id)
	}
	return ids
}

func targetTab(tabs []realTab, position string) (realTab, error) {
	switch position {
	case "first":
		return tabs[0], nil
	case "last":
		return tabs[len(tabs)-1], nil
	case "middle":
		if len(tabs) >= 3 {
			return tabs[len(tabs)/2], nil
		}
	case "active", "background":
		for _, tab := range tabs {
			if tab.active == (position == "active") {
				return tab, nil
			}
		}
	}
	return realTab{}, fmt.Errorf("position %q unavailable with %d tabs", position, len(tabs))
}

func (r *tabRig) resize(n int) error {
	for i := 0; i < 16; i++ {
		tabs, err := r.tabs()
		if err != nil {
			return err
		}
		if len(tabs) == n {
			return nil
		}
		args := []string{"tab", "new", r.session}
		if len(tabs) > n {
			args = []string{"tab", "close", r.session, "id=" + tabs[len(tabs)-1].id}
		}
		if out, err := r.cli(args...); err != nil {
			return fmt.Errorf("fixture %v: %w: %s", args, err, out)
		}
	}
	return errors.New("fixture tab count did not settle")
}

var tabUser32 = windows.NewLazySystemDLL("user32.dll")

func (r *tabRig) ownsWindow(hwnd uintptr, class string) bool {
	var pid uint32
	tabUser32.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if int(pid) != r.ghostty.Process.Pid {
		return false
	}
	var name [128]uint16
	tabUser32.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	return windows.UTF16ToString(name[:]) == class
}

func (r *tabRig) window() uintptr {
	var window uintptr
	tabUser32.NewProc("EnumWindows").Call(syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if r.ownsWindow(hwnd, "GhosttyWindow") {
			window = hwnd
			return 0
		}
		return 1
	}), 0)
	return window
}

// Deliver Win32 keyboard messages to the fixture's keyboard overlay. The
// overlay forwards physical key events to the active Ghostty surface without
// requiring focus on the operator's desktop.
func (r *tabRig) keyboard(index string) error {
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 || i >= 12 {
		return fmt.Errorf("no fixture key for index %q", index)
	}
	window := r.window()
	if !r.ownsWindow(window, "GhosttyWindow") {
		return errors.New("fixture Ghostty window not found")
	}
	var overlay uintptr
	tabUser32.NewProc("EnumChildWindows").Call(window, syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if r.ownsWindow(hwnd, "GhosttyInputOverlay") {
			overlay = hwnd
			return 0
		}
		return 1
	}), 0)
	if !r.ownsWindow(overlay, "GhosttyInputOverlay") {
		return errors.New("fixture keyboard overlay not found")
	}
	post := tabUser32.NewProc("PostMessageW")
	if result, _, err := post.Call(overlay, 0x0100, uintptr(0x70+i), 1); result == 0 {
		return fmt.Errorf("WM_KEYDOWN: %w", err)
	}
	if result, _, err := post.Call(overlay, 0x0101, uintptr(0x70+i), 0xc0000001); result == 0 {
		return fmt.Errorf("WM_KEYUP: %w", err)
	}
	return nil
}

func (r *tabRig) screenshot(path string) error {
	window := r.window()
	if !r.ownsWindow(window, "GhosttyWindow") {
		return errors.New("fixture Ghostty window not found")
	}
	// winshot's automatic capture can crop a screenshot of the desktop.
	// Use PrintWindow only, which renders the named HWND off-screen.
	out, err := testCommand(10*time.Second, r.winshot, "--handle", strconv.FormatUint(uint64(window), 10), "--method", "print", "-o", path)
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.SplitN(out, "\nUsage:", 2)[0])
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = png.DecodeConfig(file)
	return err
}

func (r *tabRig) checkMarker(tabs []realTab, marker, target string) error {
	var problems []error
	for _, tab := range tabs {
		content, err := pipe.TailTab(r.path, 30, "id="+tab.id)
		if err != nil {
			problems = append(problems, fmt.Errorf("Ghostty TAIL %s: %w", tab.id, err))
			continue
		}
		if strings.Contains(content, marker) != (tab.id == target) {
			problems = append(problems, fmt.Errorf("marker %s in %s = %t, want %t", marker, tab.id, strings.Contains(content, marker), tab.id == target))
		}
	}
	return errors.Join(problems...)
}

func (r *tabRig) step(op tabOperation, marker string) error {
	before, err := r.tabs()
	if err != nil {
		return err
	}
	if _, err := r.cli("show", r.session, "--tabs"); err != nil {
		return fmt.Errorf("baseline daemon LIST_TABS: %w", err)
	}
	var target realTab
	var problems []error
	if op.position != "" {
		target, err = targetTab(before, op.position)
		if err != nil {
			return err
		}
	}
	selector := target.index
	switch op.selector {
	case "id":
		selector = "id=" + target.id
	case "display":
		selector = "display=" + target.id
	}
	expected := []string(nil)
	wantMarker, rejection := "", ""
	command := "echo " + marker
	switch op.op {
	case "new":
		expected = []string{"tab", "new", r.session}
	case "launch":
		expected = []string{"launch", "tab-e2e", marker, "--into", r.session, "--cwd", r.dir, "--shared-cwd", "--no-wait", "--ready-timeout", "5s"}
	case "close":
		expected = []string{"tab", "close", r.session, selector}
		if len(before) == 1 {
			rejection = "last tab"
		}
	case "send":
		expected = []string{"send", r.session, "--tab", selector, command}
		wantMarker = target.id
	case "send-missing":
		expected = []string{"send", r.session, "--tab", "id=t_999999999", command}
		rejection = "no tab"
	case "send-implicit":
		expected = []string{"send", r.session, command}
		if len(before) == 1 {
			wantMarker = before[0].id
		} else {
			rejection = "--tab"
		}
	case "show":
		// Seed the intended tab via the stable ID, then exercise the CLI selector.
		if out, err := r.cli("send", r.session, "--tab", "id="+target.id, command); err != nil {
			problems = append(problems, fmt.Errorf("show fixture marker for %s: %w: %s", target.id, err, out))
		}
		wantMarker = target.id
		expected = []string{"show", r.session, "--tab", selector, "--tail", "30"}
	case "keyboard":
		err = r.keyboard(target.index)
	}
	var out string
	if expected != nil {
		out, err = r.cli(expected...)
	}
	if rejection != "" {
		if err == nil || !strings.Contains(out, rejection) {
			problems = append(problems, fmt.Errorf("wanted rejection %q, got %v: %s", rejection, err, out))
		}
	} else if err != nil {
		problems = append(problems, fmt.Errorf("%s %v: %w: %s", op.op, expected, err, out))
	}
	if op.op == "show" && !strings.Contains(out, marker) {
		problems = append(problems, fmt.Errorf("show %s did not return %s", selector, marker))
	}
	if op.op == "keyboard" {
		time.Sleep(200 * time.Millisecond)
	}
	after, err := r.tabs()
	if err != nil {
		return errors.Join(append(problems, err)...)
	}
	oldIDs, newIDs := tabIDs(before), tabIDs(after)
	wantIDs := slices.Clone(oldIDs)
	switch {
	case op.op == "new" || op.op == "launch":
		var added []string
		for _, id := range newIDs {
			if !slices.Contains(oldIDs, id) {
				added = append(added, id)
			}
		}
		if len(added) != 1 || len(newIDs) != len(oldIDs)+1 ||
			!slices.Equal(oldIDs, slices.DeleteFunc(slices.Clone(newIDs), func(id string) bool { return slices.Contains(added, id) })) {
			problems = append(problems, fmt.Errorf("expected one fresh ID and retained old IDs: %v -> %v", oldIDs, newIDs))
		} else if op.op == "launch" {
			wantMarker = added[0]
			if !strings.Contains(out, "id="+wantMarker) {
				problems = append(problems, fmt.Errorf("launch did not report id=%s: %s", wantMarker, out))
			}
		}
	case op.op == "close" && rejection == "":
		wantIDs = slices.DeleteFunc(wantIDs, func(id string) bool { return id == target.id })
		fallthrough
	default:
		if !slices.Equal(wantIDs, newIDs) {
			problems = append(problems, fmt.Errorf("expected IDs %v, saw %v", wantIDs, newIDs))
		}
	}
	if op.op == "keyboard" {
		active, _ := targetTab(after, "active")
		if active.id != target.id {
			problems = append(problems, fmt.Errorf("keyboard selected %s, want %s", active.id, target.id))
		}
	}
	switch op.op {
	case "send", "send-implicit", "send-missing", "show", "launch":
		problems = append(problems, r.checkMarker(after, marker, wantMarker))
	}
	if out, err := r.cli("show", r.session, "--tabs"); err != nil {
		problems = append(problems, fmt.Errorf("post-operation daemon LIST_TABS: %w: %s", err, out))
	} else {
		problems = append(problems, r.tabLog.checkpoint(r.session, newIDs))
	}
	return errors.Join(problems...)
}

func copyGhostty(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		src, err := os.Open(path)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.Create(target)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, src)
		return errors.Join(err, dst.Close())
	})
}

func tabSnapshot(t *testing.T, path string) []byte {
	t.Helper()
	// The LIST IPC is read-only and does not auto-start a production daemon.
	t.Setenv("DECKPILOT_INSTANCE", "")
	t.Setenv("DECKPILOT_PIPE_SUFFIX", "")
	raw, err := daemon.DaemonList()
	if err != nil {
		t.Errorf("production list: %v", err)
	}
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Errorf("snapshot: %v", err)
	}
	return []byte(raw)
}

func tabInventory(raw []byte) (map[string][]string, error) {
	var sessions []struct {
		Name string
		Tabs []struct{ ID string }
	}
	err := json.Unmarshal(raw, &sessions)
	inventory := map[string][]string{}
	for _, session := range sessions {
		ids := []string{}
		for _, tab := range session.Tabs {
			ids = append(ids, tab.ID)
		}
		inventory[session.Name] = ids
	}
	return inventory, err
}

func TestTabOperationsRealGhostty(t *testing.T) {
	if testing.Short() {
		t.Skip("requires an interactive Windows desktop")
	}
	profile := os.Getenv("USERPROFILE")
	root := filepath.Join(profile, ".agents", "scratch", "deckpilot", "tab-e2e", time.Now().Format("20060102-150405.000"))
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Logf("artifacts: %s", root)
	cases := tabCases()
	t.Logf("planned %d cases (1, 2, 3, 4, 6 tabs)", len(cases))

	before := tabSnapshot(t, filepath.Join(root, "existing-before.json"))
	defer func() {
		after := tabSnapshot(t, filepath.Join(root, "existing-after.json"))
		old, e1 := tabInventory(before)
		current, e2 := tabInventory(after)
		if err := errors.Join(e1, e2); err != nil {
			t.Errorf("existing session inventory: %v", err)
			return
		}
		if !reflect.DeepEqual(old, current) {
			t.Errorf("existing session inventory changed: before=%v after=%v", old, current)
		}
	}()
	repo := filepath.Join(profile, "ghostty-win")
	commit, err := testCommand(10*time.Second, "git", "-C", repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("Ghostty commit: %v: %s", err, commit)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := copyGhostty(filepath.Join(repo, "zig-out-winui3", "bin"), bin); err != nil {
		t.Fatal(err)
	}
	// Default deckpilot discovery scans the process name ghostty.exe. Keep the
	// fixture out of that scan while scoped discovery reaches it by exact PID.
	ghosttyExe := filepath.Join(bin, "ghostty-tab-e2e.exe")
	if err := os.Rename(filepath.Join(bin, "ghostty.exe"), ghosttyExe); err != nil {
		t.Fatal(err)
	}
	postCopyCommit, err := testCommand(10*time.Second, "git", "-C", repo, "rev-parse", "HEAD")
	if err != nil || postCopyCommit != commit {
		t.Fatalf("Ghostty source HEAD moved during copy: %s -> %s (%v)", commit, postCopyCommit, err)
	}
	version, err := os.ReadFile(filepath.Join(bin, "ghostty_version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ghostty-build.txt"), []byte(commit+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ghostty_version.txt"), version, 0600); err != nil {
		t.Fatal(err)
	}

	results, err := os.Create(filepath.Join(root, "cases.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer results.Close()
	fmt.Fprintln(results, "case\tinitial_tabs\tsteps\tstatus\tdetail")
	attempted, started, passed := 0, 0, 0
	suite := t
	var r *tabRig
	lastCount, totalReads, totalTransitions := 0, 0, 0
	finishRig := func() {
		if r == nil {
			return
		}
		if err := r.tabLog.read(r.session); err != nil {
			t.Error(err)
		}
		totalReads += r.tabLog.seen
		totalTransitions += r.tabLog.transitions
		r.stop()
		r = nil
	}
	defer finishRig()
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			attempted++
			var problems []error
			// Retain tabs already in the fixture and resize only as needed.
			// Fresh markers distinguish the case from earlier output.
			if r == nil || lastCount != tc.count {
				finishRig()
				r = startTabRig(suite, t, root, ghosttyExe, profile)
				lastCount = tc.count
			}
			setupErr := r.resize(tc.count)
			if setupErr != nil {
				problems = append(problems, fmt.Errorf("initial fixture: %w", setupErr))
				finishRig()
				r = startTabRig(suite, t, root, ghosttyExe, profile)
				setupErr = r.resize(tc.count)
			}
			if setupErr != nil {
				problems = append(problems, fmt.Errorf("replacement fixture: %w", setupErr))
			} else {
				started++
				for j, op := range tc.steps {
					if err := r.step(op, fmt.Sprintf("DPE2E_%04d_%d", i, j)); err != nil {
						problems = append(problems, fmt.Errorf("step %d %v: %w", j+1, op, err))
					}
				}
			}
			png := filepath.Join(root, tc.name+".png")
			if err := r.screenshot(png); err != nil {
				problems = append(problems, fmt.Errorf("screenshot: %w", err))
			}
			status, detail := "pass", ""
			if err := errors.Join(problems...); err != nil {
				status, detail = "fail", err.Error()
				t.Error(err)
			} else {
				passed++
			}
			fmt.Fprintf(results, "%s\t%d\t%v\t%s\t%q\n", tc.name, tc.count, tc.steps, status, detail)
		})
	}
	t.Logf("planned=%d attempted=%d started=%d passed=%d failed=%d", len(cases), attempted, started, passed, attempted-passed)
	finishRig()
	if totalReads == 0 || (attempted == len(cases) && totalTransitions == 0) {
		t.Errorf("tab log lacks successful transitions (%d reads, %d transitions)", totalReads, totalTransitions)
	} else {
		t.Logf("tab log: %d successful reads, %d ID-set transitions", totalReads, totalTransitions)
	}
}

func startTabRig(suite, t *testing.T, root, ghosttyExe, profile string) *tabRig {
	t.Helper()
	dir := suite.TempDir()
	instance := fmt.Sprintf("tab-e2e-%d-%x", os.Getpid(), time.Now().UnixNano()&0xffffff)
	suite.Setenv("DECKPILOT_INSTANCE", instance)
	suite.Setenv("DECKPILOT_PIPE_SUFFIX", "")
	suite.Setenv("DECKPILOT_SINGLETON_MUTEX_SUFFIX", "")
	suite.Setenv("DECKPILOT_HOME", dir)
	suite.Setenv("DECKPILOT_CALLER", instance)
	t.Logf("daemon pipe %s, mutex Global\\deckpilot-daemon-singleton-%s, state %s, WebSocket off", daemon.IPCPipePath(), instance, dir)
	if daemon.Instance() != instance || daemon.IPCPipePath() == `\\.\pipe\deckpilot-daemon` {
		t.Fatal("test daemon IPC is not isolated")
	}
	if _, err := daemon.RunningDaemonVersion(); err == nil {
		t.Fatal("test daemon pipe is already in use")
	}
	r := tabRig{dir: dir, winshot: filepath.Join(profile, "winshot", "winshot.exe")}
	r.tabLog.path = filepath.Join(dir, "deckpilot-daemon-"+instance+"-tabs.jsonl")
	if configured := os.Getenv("DECKPILOT_E2E_WINSHOT"); configured != "" {
		r.winshot = configured
	}
	// A deterministic local shell stands in for an agent so no external model
	// call is made. Its prompt marks readiness and echoes the submitted marker.
	agents := `{"tab-e2e":{"cmd":"cmd.exe","args":["/k","prompt TAB_E2E_READY$G"],"ready_str":"TAB_E2E_READY>"}}`
	if err := os.WriteFile(filepath.Join(dir, "agents.json"), []byte(agents), 0600); err != nil {
		t.Fatal(err)
	}
	output, err := os.Create(filepath.Join(root, "ghostty-"+instance+".log"))
	if err != nil {
		t.Fatal(err)
	}
	suite.Cleanup(func() { _ = output.Close() })
	args := []string{"--config-default-files=false", "--command=cmd.exe", "--shell-integration=none"}
	for i := 1; i <= 12; i++ {
		args = append(args, fmt.Sprintf("--keybind=f%d=goto_tab:%d", i, i))
	}
	r.ghostty = exec.Command(ghosttyExe, args...)
	r.ghostty.Dir = dir
	r.ghostty.Env = append(os.Environ(), "GHOSTTY_CONTROL_PLANE=1", "GHOSTTY_SESSION_NAME=", "GHOSTTY_CP_CACHE_MS=0", "KS_NO_ACTIVATE=visible", "LOCALAPPDATA="+dir, "APPDATA="+dir)
	r.ghostty.Stdout, r.ghostty.Stderr = output, output
	if err := r.ghostty.Start(); err != nil {
		t.Fatal(err)
	}

	r.stop = func() {
		_ = r.ghostty.Process.Kill()
		if err := r.ghostty.Wait(); err != nil {
			suite.Logf("Ghostty fixture PID %d exit: %v", r.ghostty.Process.Pid, err)
		}
		_ = output.Close()
	}
	suite.Cleanup(func() { r.stop() })
	pid := r.ghostty.Process.Pid
	r.session = fmt.Sprintf("ghostty-%d", pid)
	r.path = fmt.Sprintf(`\\.\pipe\ghostty-winui3-ghostty-%d-%d`, pid, pid)
	suite.Setenv("DECKPILOT_GHOSTTY_PID", strconv.Itoa(pid))
	deadline := time.Now().Add(20 * time.Second)
	for err = pipe.Ping(r.path); err != nil && time.Now().Before(deadline); err = pipe.Ping(r.path) {
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("fixture Ghostty PID %d pipe %s: %v", pid, r.path, err)
	}

	daemonLog, err := os.Create(filepath.Join(root, "daemon-console-"+instance+".log"))
	if err != nil {
		t.Fatal(err)
	}
	suite.Cleanup(func() { _ = daemonLog.Close() })
	server := exec.Command(deckpilotExe, "daemon")
	server.Stdout, server.Stderr = daemonLog, daemonLog
	server.Env = append(os.Environ(), "TMP="+dir, "TEMP="+dir)
	server.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	stopGhostty := r.stop
	var stopped bool
	r.stop = func() {
		if stopped {
			return
		}
		stopped = true
		_ = server.Process.Kill()
		_ = server.Wait()
		for _, suffix := range []string{".log", "-tabs.jsonl"} {
			name := "deckpilot-daemon-" + instance + suffix
			if data, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
				_ = os.WriteFile(filepath.Join(root, name), data, 0600)
			}
		}
		_ = daemonLog.Close()
		stopGhostty()
	}
	deadline = time.Now().Add(15 * time.Second)
	for {
		raw, err := daemon.DaemonList()
		if err == nil {
			inventory, err := tabInventory([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := inventory[r.session]; ok && len(inventory) == 1 {
				break
			}
			if len(inventory) != 0 {
				t.Fatalf("unexpected test daemon sessions: %v", inventory)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("test daemon did not discover %s: %v", r.session, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	capabilities, _ := pipe.SendRecv(r.path, "CAPABILITIES")
	t.Logf("Ghostty capabilities: %s", capabilities)
	if err := os.WriteFile(filepath.Join(root, "capabilities-"+instance+".txt"), []byte(capabilities), 0600); err != nil {
		t.Fatal(err)
	}
	return &r
}

type tabLogVerifier struct {
	path              string
	offset            int64
	previous          []string
	seen, transitions int
}

func (v *tabLogVerifier) checkpoint(session string, ids []string) error {
	seen := v.seen
	err := v.read(session)
	ids = slices.Clone(ids)
	slices.Sort(ids)
	if v.seen == seen || !slices.Equal(ids, v.previous) {
		err = errors.Join(err, fmt.Errorf("tab log missing post-operation ID set %v (last %v)", ids, v.previous))
	}
	return err
}

func (v *tabLogVerifier) read(session string) error {
	file, err := os.Open(v.path)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(v.offset, io.SeekStart); err != nil {
		return err
	}
	dec := json.NewDecoder(file)
	start := v.offset
	var problems []error
	for {
		var record struct {
			Session, Error string
			Tabs           []struct{ ID string }
			TabsChanged    bool `json:"tabs_changed"`
		}
		err := dec.Decode(&record)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.Join(append(problems, err)...)
		}
		v.offset = start + dec.InputOffset()
		if record.Session != session {
			problems = append(problems, fmt.Errorf("tab log includes unexpected session %q", record.Session))
			continue
		}
		var ids []string
		for _, tab := range record.Tabs {
			ids = append(ids, tab.ID)
		}
		slices.Sort(ids)
		want := record.Error == "" && v.seen > 0 && !slices.Equal(v.previous, ids)
		if want != record.TabsChanged {
			problems = append(problems, fmt.Errorf("tab log transition %v -> %v: tabs_changed=%t", v.previous, ids, record.TabsChanged))
		}
		if record.Error == "" {
			v.previous = ids
			v.seen++
		}
		if want {
			v.transitions++
		}
	}
	return errors.Join(problems...)
}
