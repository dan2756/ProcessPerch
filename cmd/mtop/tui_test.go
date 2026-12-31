package main

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func stripANSI(s string) string { return ansiRE.ReplaceAllString(s, "") }

// testUI returns a ui fed from a fixed snapshot.
func testUI(t *testing.T, procs []Process) *ui {
	t.Helper()
	u := newUI(options{interval: 2 * time.Second})
	u.snapshot = func() ([]Process, error) { return procs, nil }
	u.kill = func(int, syscall.Signal) error {
		t.Fatal("test tried to send a real signal")
		return nil
	}
	u.now = func() time.Time { return time.Date(2025, 10, 25, 19, 38, 13, 0, time.UTC) }
	u.refresh()
	return u
}

func screen(u *ui, w, h int) []string {
	lines := u.lines(w, h)
	for i := range lines {
		lines[i] = stripANSI(lines[i])
	}
	return lines
}

func TestRenderDarwin(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	lines := screen(u, 100, 12)
	if len(lines) != 12 {
		t.Fatalf("got %d lines, want 12", len(lines))
	}
	for i, l := range lines {
		if n := utf8.RuneCountInString(l); n > 100 {
			t.Errorf("line %d is %d wide: %q", i, n, l)
		}
	}
	if !strings.HasPrefix(lines[0], "mtop  63 processes in ") || !strings.HasSuffix(lines[0], "19:38:13") {
		t.Errorf("title = %q", lines[0])
	}
	if !strings.Contains(lines[1], "PROCS") || !strings.Contains(lines[1], "PIDS") {
		t.Errorf("header = %q", lines[1])
	}
	if !strings.HasPrefix(lines[2], ">▸ Google Chrome ") || !strings.Contains(lines[2], "   14   52.5  2.9G ") {
		t.Errorf("first row = %q", lines[2])
	}
	if !strings.Contains(lines[2], " 706 701 640 612 ") {
		t.Errorf("first row pids = %q", lines[2])
	}
}

func TestCursorMovement(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	u.lines(100, 12)
	press := func(s string) {
		for _, k := range parseKeys([]byte(s)) {
			if u.handleKey(k) {
				t.Fatalf("unexpected quit on %q", s)
			}
		}
	}

	press("jj")
	if u.cursor != 2 {
		t.Errorf("cursor after jj = %d", u.cursor)
	}
	press("\x1b[A")
	if u.cursor != 1 {
		t.Errorf("cursor after up = %d", u.cursor)
	}
	press("kkkk")
	if u.cursor != 0 {
		t.Errorf("cursor clamps at top, got %d", u.cursor)
	}
	press("G")
	if want := len(u.visible()) - 1; u.cursor != want {
		t.Errorf("cursor after G = %d, want %d", u.cursor, want)
	}
	// The selected row must be on screen after scrolling.
	lines := screen(u, 100, 12)
	found := false
	for _, l := range lines {
		if strings.HasPrefix(l, ">") {
			found = true
		}
	}
	if !found {
		t.Error("selected row scrolled off screen")
	}

	if !u.handleKey(key{kind: keyRune, r: 'q'}) || !u.handleKey(key{kind: keyCtrlC}) {
		t.Error("q and ctrl-c should quit")
	}
}

func TestTopLimitsGroups(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	u.top = 3
	if n := len(u.visible()); n != 3 {
		t.Fatalf("visible = %d groups, want 3", n)
	}
	lines := screen(u, 100, 12)
	if !strings.Contains(lines[0], "in 3 groups") {
		t.Errorf("title = %q", lines[0])
	}
}

func TestSnapshotErrorKeepsLastGroups(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	u.snapshot = func() ([]Process, error) { return nil, errors.New("ps: exit status 1") }
	u.refresh()
	lines := screen(u, 100, 12)
	if !strings.HasPrefix(lines[2], ">▸ Google Chrome") {
		t.Errorf("groups dropped after error: %q", lines[2])
	}
	if last := lines[len(lines)-1]; last != "error: ps: exit status 1" {
		t.Errorf("status = %q", last)
	}
}

func TestRenderStripsTerminalControls(t *testing.T) {
	const injected = "\x1b]0;pwned\x07"
	u := testUI(t, []Process{
		{PID: 10, CPU: 5, RSS: 4096, Comm: "/Applications/Bad" + injected + ".app/Contents/MacOS/Bad"},
		{PID: 12, CPU: 4, RSS: 2048, Comm: "/Applications/Bad" + injected + ".app/Contents/MacOS/Helper\x1b[2J"},
	})
	raw := u.render(80, 16)
	if strings.Contains(raw, "\x1b]0;pwned") || strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x07") {
		t.Fatalf("control characters leaked into the frame: %q", raw)
	}
	lines := screen(u, 80, 16)
	if !strings.Contains(lines[2], "Bad?]0;pwned?") {
		t.Fatalf("group row = %q", lines[2])
	}
	for i, l := range lines {
		if w := displayWidth(l); w > 80 {
			t.Errorf("line %d is %d wide: %q", i, w, l)
		}
	}
	press(t, u, "\r")
	raw = u.render(80, 16)
	if strings.Contains(raw, "\x1b]0;pwned") || strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x07") {
		t.Fatalf("expanded frame leaked controls: %q", raw)
	}
	expanded := screen(u, 80, 16)
	if !strings.Contains(expanded[4], "Helper?[2J") {
		t.Errorf("child row = %q", expanded[4])
	}
}

func TestRenderTinyTerminal(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_linux.txt"))
	for _, size := range [][2]int{{10, 3}, {20, 4}, {30, 5}} {
		for _, l := range screen(u, size[0], size[1]) {
			if utf8.RuneCountInString(l) > size[0] {
				t.Errorf("%dx%d: line too wide: %q", size[0], size[1], l)
			}
		}
	}

	// The too-small frame still covers every row, so nothing from the
	// previous, larger frame is left on screen.
	if lines := screen(u, 15, 3); !reflect.DeepEqual(lines, []string{"mtop: terminal…", "", ""}) {
		t.Errorf("15x3 = %q", lines)
	}
	if n := strings.Count(u.render(15, 3), escClearLine); n != 3 {
		t.Errorf("15x3 frame clears %d lines, want 3", n)
	}
}

func TestRenderWideNames(t *testing.T) {
	const nfd = "Übersicht" // as macOS file names often are
	u := testUI(t, []Process{
		{PID: 10, CPU: 3, RSS: 1 << 20, Comm: "/usr/libexec/watchdogd"},
		{PID: 20, CPU: 2, RSS: 1 << 20, Comm: "/Applications/" + nfd + ".app/Contents/MacOS/" + nfd},
		{PID: 30, CPU: 1, RSS: 1 << 20, Comm: "/Applications/漢字漢字漢.app/Contents/MacOS/漢字漢字漢"},
		{PID: 40, CPU: 0, RSS: 1 << 20, Comm: "/Applications/漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢.app/Contents/MacOS/x"},
	})
	check := func(lines []string, width int) {
		t.Helper()
		col := strings.Index(lines[1], "PROCS") + len("PROCS")
		for i, l := range lines {
			if w := displayWidth(l); w > width {
				t.Errorf("line %d is %d columns wide, want at most %d: %q", i, w, width, l)
			}
			if i < 2 || i >= len(lines)-1 || l == "" {
				continue
			}
			// The process count ends under the end of PROCS.
			if displayCol(l, "1 ") != col-1 {
				t.Errorf("line %d: count not under PROCS: %q", i, l)
			}
		}
	}
	check(screen(u, 70, 8), 70)
	press(t, u, "G") // the selected row is padded to the full width
	check(screen(u, 70, 8), 70)
	press(t, u, "/漢\r")
	lines := screen(u, 70, 8)
	if !strings.HasPrefix(lines[0], "mtop  4 processes in 2 groups") {
		t.Errorf("title = %q", lines[0])
	}
	check(lines, 70)
}

// displayCol is the terminal column at which sub first appears in s.
func displayCol(s, sub string) int {
	i := strings.Index(s, sub)
	if i < 0 {
		return -1
	}
	return displayWidth(s[:i])
}

// press feeds raw terminal input to the ui.
func press(t *testing.T, u *ui, s string) {
	t.Helper()
	for _, k := range parseKeys([]byte(s)) {
		if u.handleKey(k) {
			t.Fatalf("unexpected quit on %q", s)
		}
	}
}

func TestRenderEmojiPresentationNames(t *testing.T) {
	u := testUI(t, []Process{
		{PID: 10, CPU: 3, RSS: 1 << 20, Comm: "/Applications/Warn⚠️.app/Contents/MacOS/Warn"},
		{PID: 20, CPU: 2, RSS: 1 << 20, Comm: "/Applications/Love❤️.app/Contents/MacOS/Love"},
		{PID: 30, CPU: 1, RSS: 1 << 20, Comm: "plain"},
	})
	lines := screen(u, 70, 8)
	col := strings.Index(lines[1], "PROCS") + len("PROCS")
	for i, l := range lines {
		if w := displayWidth(l); w > 70 {
			t.Errorf("line %d is %d columns wide: %q", i, w, l)
		}
		if i < 2 || i >= len(lines)-1 || l == "" {
			continue
		}
		if displayCol(l, "1 ") != col-1 {
			t.Errorf("line %d: count not under PROCS: %q", i, l)
		}
	}
}

func TestLargeCPUStaysAligned(t *testing.T) {
	u := testUI(t, []Process{
		{PID: 10, CPU: 12345.6, RSS: 1023, Comm: "busy"},
		{PID: 11, CPU: 1.2, RSS: 2048, Comm: "idle"},
	})
	check := func(lines []string) {
		t.Helper()
		header := lines[1]
		cpuEnd := displayCol(header, "CPU%") + len("CPU%")
		memEnd := displayCol(header, "MEM") + len("MEM")
		if cpuEnd < len("CPU%") || memEnd < len("MEM") {
			t.Fatalf("header %q", header)
		}
		for _, l := range lines[2 : len(lines)-1] {
			if strings.Contains(l, "12345.6") {
				if got := displayCol(l, "12345.6") + len("12345.6"); got != cpuEnd {
					t.Errorf("cpu ends at %d, want %d: %q", got, cpuEnd, l)
				}
			}
			if strings.Contains(l, "1.2") {
				if got := displayCol(l, "1.2") + len("1.2"); got != cpuEnd {
					t.Errorf("cpu ends at %d, want %d: %q", got, cpuEnd, l)
				}
			}
			for _, mem := range []string{"1023B", "2.0K"} {
				if strings.Contains(l, mem) {
					if got := displayCol(l, mem) + len(mem); got != memEnd {
						t.Errorf("mem ends at %d, want %d: %q", got, memEnd, l)
					}
				}
			}
			if w := displayWidth(l); w > 80 {
				t.Errorf("line is %d wide: %q", w, l)
			}
		}
	}
	check(screen(u, 80, 8))
	press(t, u, "\r")
	check(screen(u, 80, 8))

	// Small values keep the original column widths.
	small := u.layout(80, []Group{{Name: "a", CPU: 1, Procs: []Process{{CPU: 1}}}})
	if small.cpuW != cpuW || small.countW != countW {
		t.Fatalf("small layout cpuW=%d countW=%d", small.cpuW, small.countW)
	}
	wide := u.layout(120, []Group{
		{Name: "busy", CPU: 12345.6, Procs: []Process{{CPU: 12345.6}}},
		{Name: "many", Procs: make([]Process, 100000)},
	})
	if wide.cpuW != 7 || wide.countW != 6 {
		t.Fatalf("wide layout cpuW=%d countW=%d, want 7 and 6", wide.cpuW, wide.countW)
	}
}

func TestExpandGroup(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	press(t, u, "\r")
	lines := screen(u, 120, 30)
	if !strings.HasPrefix(lines[2], ">▾ Google Chrome ") {
		t.Fatalf("group row = %q", lines[2])
	}
	if !strings.Contains(lines[3], "  Google Chrome Helper (Renderer)") || !strings.HasSuffix(lines[3], "  706") {
		t.Errorf("first child = %q", lines[3])
	}
	if !strings.Contains(lines[16], "chrome_crashpad_handler") {
		t.Errorf("last child = %q", lines[16])
	}
	if !strings.HasPrefix(lines[17], " ▸ Docker ") {
		t.Errorf("row after children = %q", lines[17])
	}

	// The cursor stays on group rows: j skips over the children.
	press(t, u, "j")
	if g := u.selected(); g == nil || g.Name != "Docker" {
		t.Errorf("selected after j = %+v", g)
	}
	press(t, u, "ke")
	if lines := screen(u, 120, 30); !strings.HasPrefix(lines[3], " ▸ Docker") {
		t.Errorf("after collapse row 3 = %q", lines[3])
	}
}

func TestFilter(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	press(t, u, "/studio")
	if !u.filtering {
		t.Fatal("not in filter mode")
	}
	if got := groupNames(u.visible()); !reflect.DeepEqual(got, []string{"Visual Studio Code"}) {
		t.Errorf("visible = %v", got)
	}
	lines := screen(u, 100, 12)
	if last := lines[len(lines)-1]; last != "/studio " {
		t.Errorf("prompt = %q", last)
	}

	// Typed letters go to the prompt, not to the key bindings, even after
	// one backspace too many on the empty prompt.
	press(t, u, strings.Repeat("\x7f", 7)+"xq")
	if !u.filtering || u.filter != "xq" {
		t.Errorf("filtering=%v filter=%q", u.filtering, u.filter)
	}
	press(t, u, "\x7f\x7fCODE\r")
	if u.filtering || u.filter != "CODE" {
		t.Errorf("after enter: filtering=%v filter=%q", u.filtering, u.filter)
	}
	if got := groupNames(u.visible()); !reflect.DeepEqual(got, []string{"Visual Studio Code", "Xcode"}) {
		t.Errorf("case-insensitive match = %v", got)
	}
	if !strings.Contains(screen(u, 120, 12)[0], `filter "CODE"`) {
		t.Error("title does not show the active filter")
	}
	press(t, u, "\x1b")
	if u.filter != "" || len(u.visible()) != len(u.groups) {
		t.Errorf("esc did not clear the filter")
	}

	press(t, u, "/zzz")
	if lines := screen(u, 100, 12); !strings.Contains(lines[2], `no app matches "zzz"`) {
		t.Errorf("empty filter row = %q", lines[2])
	}
	press(t, u, "\x1b")
	if u.filtering || u.filter != "" {
		t.Error("esc in prompt should cancel")
	}
}

func TestFilterMatchesDecomposedAppName(t *testing.T) {
	const nfd = "U\u0308bersicht"
	u := testUI(t, []Process{
		{PID: 1, CPU: 2, Comm: "/Applications/" + nfd + ".app/Contents/MacOS/" + nfd},
		{PID: 2, CPU: 1, Comm: "other"},
	})
	// Typed text is NFC; the app path macOS returns is NFD.
	press(t, u, "/\u00dcber")
	if got := groupNames(u.visible()); !reflect.DeepEqual(got, []string{nfd}) {
		t.Fatalf("visible = %v, want %s", got, nfd)
	}
	press(t, u, "\x1b/uber")
	if got := groupNames(u.visible()); len(got) != 0 {
		t.Fatalf("umlautless filter matched %v", got)
	}
}

func TestEmptyFilterKeepsSelection(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	press(t, u, "jj")
	want := u.selected()
	if want == nil {
		t.Fatal("nothing selected")
	}
	key, name := want.Key, want.Name

	// No app name contains '@', including after a refresh.
	press(t, u, "/@")
	if n := len(u.visible()); n != 0 {
		t.Fatalf("visible = %d, want 0", n)
	}
	if u.selKey != key {
		t.Fatalf("selKey = %q, want %q", u.selKey, key)
	}
	u.refresh()
	if u.selKey != key {
		t.Fatalf("refresh cleared selKey to %q", u.selKey)
	}
	var killed bool
	u.kill = func(int, syscall.Signal) error {
		killed = true
		return nil
	}
	press(t, u, "x")
	if killed {
		t.Fatal("x signalled an app that is not on screen")
	}
	press(t, u, "\x1b")
	if g := u.selected(); g == nil || g.Key != key || g.Name != name {
		t.Fatalf("after esc, selected %+v, want %s", g, name)
	}
}

func TestSortCycle(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	press(t, u, "s")
	if u.sort != sortMem || u.visible()[0].Name != "Google Chrome" || u.visible()[1].Name != "Docker" {
		t.Errorf("sort %s: %v", u.sort, groupNames(u.visible()[:3]))
	}
	press(t, u, "s")
	if u.sort != sortName || u.visible()[0].Name != "1Password" {
		t.Errorf("sort %s: %v", u.sort, groupNames(u.visible()[:3]))
	}
	press(t, u, "s")
	if u.sort != sortCount || u.visible()[0].Name != "Google Chrome" || u.visible()[1].Name != "Visual Studio Code" {
		t.Errorf("sort %s: %v", u.sort, groupNames(u.visible()[:3]))
	}
	press(t, u, "s")
	if u.sort != sortCPU {
		t.Errorf("sort did not wrap around: %s", u.sort)
	}
	if last := screen(u, 100, 12)[11]; last != "sorted by cpu" {
		t.Errorf("status = %q", last)
	}
}

func TestKillSelectedGroup(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	var sent []int
	var sig syscall.Signal
	u.kill = func(pid int, s syscall.Signal) error {
		sent = append(sent, pid)
		sig = s
		return nil
	}
	press(t, u, "x")
	if len(sent) != 14 || sig != syscall.SIGTERM {
		t.Fatalf("sent %v to %v", sig, sent)
	}
	if !u.refreshSoon {
		t.Error("kill should ask for an early refresh")
	}
	lines := screen(u, 100, 12)
	if last := lines[len(lines)-1]; last != "sent SIGTERM to 14 processes of Google Chrome" {
		t.Errorf("status = %q", last)
	}

	// The status line goes back to the key help after a while.
	u.now = func() time.Time { return time.Date(2025, 10, 25, 19, 38, 30, 0, time.UTC) }
	if last := screen(u, 100, 12)[11]; last != keyHelp {
		t.Errorf("status after timeout = %q", last)
	}
}

func TestKillRefusesProtected(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	u.kill = func(pid int, _ syscall.Signal) error {
		t.Errorf("signalled protected pid %d", pid)
		return nil
	}
	for _, name := range []string{"launchd", "kernel_task"} {
		press(t, u, "/"+name+"\r")
		if g := u.selected(); g == nil || g.Name != name {
			t.Fatalf("selected %+v, want %s", g, name)
		}
		press(t, u, "X")
		if !strings.HasPrefix(u.status, "refusing to signal "+name) {
			t.Errorf("status = %q", u.status)
		}
		press(t, u, "\x1b")
	}

	u.self = 1650 // pretend we are the mtop process in the fixture
	press(t, u, "/mtop\rx")
	if !strings.HasPrefix(u.status, "refusing to signal mtop") {
		t.Errorf("status = %q", u.status)
	}
}

func TestHooksFireFromTUI(t *testing.T) {
	procs := loadFixture(t, "ps_darwin.txt")
	u := newUI(options{interval: 2 * time.Second, hooks: []hook{mustHook(t, "mem>2G:say big")}, cooldown: time.Minute})
	u.snapshot = func() ([]Process, error) { return procs, nil }
	u.now = func() time.Time { return time.Date(2025, 11, 2, 22, 32, 27, 0, time.UTC) }
	var fired []string
	u.runHook = func(f firing) error {
		fired = append(fired, f.group.Name)
		return nil
	}
	u.refresh()
	u.refresh()
	if want := []string{"Google Chrome", "Docker"}; !reflect.DeepEqual(fired, want) {
		t.Errorf("fired %v, want %v", fired, want)
	}
	lines := screen(u, 120, 12)
	if !strings.Contains(lines[0], "  1 hook") {
		t.Errorf("title = %q", lines[0])
	}
	if last := lines[11]; last != "hook mem>2G fired for Docker (cpu 16.8%, mem 2.4G, 4 processes)" {
		t.Errorf("status = %q", last)
	}
}

func TestCursorFollowsAppAcrossRefreshes(t *testing.T) {
	procs := []Process{
		{PID: 10, CPU: 50, Comm: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
		{PID: 20, CPU: 30, Comm: "/Applications/Slack.app/Contents/MacOS/Slack"},
		{PID: 30, CPU: 10, Comm: "/Applications/Safari.app/Contents/MacOS/Safari"},
	}
	u := testUI(t, procs)
	var sent []int
	u.kill = func(pid int, _ syscall.Signal) error {
		sent = append(sent, pid)
		return nil
	}
	press(t, u, "j")
	if g := u.selected(); g.Name != "Slack" {
		t.Fatalf("selected %s, want Slack", g.Name)
	}

	// Safari gets busy and Slack drops to the bottom of the CPU order.
	procs[1].CPU, procs[2].CPU = 1, 90
	u.refresh()
	if got := groupNames(u.visible()); !reflect.DeepEqual(got, []string{"Safari", "Google Chrome", "Slack"}) {
		t.Fatalf("order = %v", got)
	}
	if g := u.selected(); g.Name != "Slack" || u.cursor != 2 {
		t.Errorf("cursor moved to %s (row %d), want Slack", g.Name, u.cursor)
	}
	press(t, u, "x")
	if !reflect.DeepEqual(sent, []int{20}) {
		t.Errorf("x signalled %v, want Slack's pid 20", sent)
	}

	// Changing the sort order keeps the selection too.
	press(t, u, "s") // mem: all zero, so CPU order
	press(t, u, "s") // name
	if g := u.selected(); g.Name != "Slack" || u.cursor != 2 {
		t.Errorf("after sort by name: %s at row %d", g.Name, u.cursor)
	}

	// Clearing a filter keeps the app that was found.
	press(t, u, "/chr\r")
	press(t, u, "\x1b")
	if g := u.selected(); g.Name != "Google Chrome" {
		t.Errorf("after clearing filter: %s", g.Name)
	}

	// When the selected app quits, the cursor stays where it was.
	press(t, u, "gj")
	if g := u.selected(); g.Name != "Safari" {
		t.Fatalf("selected %s, want Safari", g.Name)
	}
	u.snapshot = func() ([]Process, error) { return procs[:2], nil }
	u.refresh()
	if g := u.selected(); g == nil || g.Name != "Slack" || u.cursor != 1 {
		t.Errorf("after Safari quit: %+v at row %d", g, u.cursor)
	}
}

func TestAltXDoesNotKill(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	var killed bool
	u.kill = func(int, syscall.Signal) error {
		killed = true
		return nil
	}
	press(t, u, "\x1bx\x1bX")
	if killed {
		t.Fatal("option-x signalled the selected app")
	}
	if u.filter != "" || u.filtering {
		t.Fatalf("option-x edited the filter: filtering=%v filter=%q", u.filtering, u.filter)
	}

	press(t, u, "/chrome")
	press(t, u, "\x1bx")
	if !u.filtering || u.filter != "chrome" {
		t.Fatalf("option-x while filtering: filtering=%v filter=%q", u.filtering, u.filter)
	}
	if killed {
		t.Fatal("option-x while filtering signalled the selected app")
	}
}

func TestPageMovesByAScreen(t *testing.T) {
	u := testUI(t, loadFixture(t, "ps_darwin.txt"))
	lines := screen(u, 100, 12)
	if u.bodyH != 9 {
		t.Fatalf("bodyH = %d, want 9", u.bodyH)
	}
	if !strings.HasPrefix(lines[2], ">▸ Google Chrome") {
		t.Fatalf("top row = %q", lines[2])
	}

	press(t, u, "\x1b[6~") // page down
	lines = screen(u, 100, 12)
	if u.cursor != 9 || u.offset != 9 {
		t.Fatalf("after page down: cursor %d offset %d, want 9 and 9", u.cursor, u.offset)
	}
	if g := u.selected(); g == nil || g.Name != "gopls" || !strings.Contains(lines[2], "gopls") {
		t.Fatalf("top row = %q, selected %+v", lines[2], g)
	}
	// One row of scroll would have left Docker at the top.
	if strings.Contains(lines[2], "Docker") {
		t.Fatalf("page down only moved one row: %q", lines[2])
	}

	// A refresh must not yank the viewport back.
	u.refresh()
	lines = screen(u, 100, 12)
	if u.offset != 9 || !strings.Contains(lines[2], "gopls") {
		t.Fatalf("refresh moved the page: offset %d, top %q", u.offset, lines[2])
	}

	press(t, u, "\x1b[5~") // page up, back to the top row
	lines = screen(u, 100, 12)
	if u.cursor != 0 || u.offset != 0 || !strings.Contains(lines[2], "Google Chrome") {
		t.Fatalf("page up: cursor %d offset %d, top %q", u.cursor, u.offset, lines[2])
	}

	// From the bottom row of this screen, the next page keeps that row.
	for range u.bodyH - 1 {
		press(t, u, "j")
	}
	if u.cursor != 8 || u.offset != 0 {
		t.Fatalf("before paging from the bottom row: cursor %d offset %d", u.cursor, u.offset)
	}
	press(t, u, "\x1b[6~")
	lines = screen(u, 100, 12)
	if u.cursor != 17 || u.offset != 9 {
		t.Fatalf("page from the bottom row: cursor %d offset %d, want 17 and 9", u.cursor, u.offset)
	}
	if g := u.selected(); g == nil || !strings.Contains(lines[10], g.Name) {
		t.Errorf("selection not on the bottom row: %q, selected %+v", lines[10], g)
	}
}

func TestPageScrollsExpandedGroup(t *testing.T) {
	procs := []Process{{
		PID: 2, CPU: 500, RSS: 4096,
		Comm: "/Applications/Other.app/Contents/MacOS/Other",
	}}
	for i := range 20 {
		procs = append(procs, Process{
			PID: 100 + i, CPU: float64(20 - i), RSS: 2048,
			Comm: "/Applications/Big.app/Contents/MacOS/Big",
		})
	}
	u := testUI(t, procs)
	press(t, u, "j\r") // select Big and expand it
	screen(u, 80, 12)
	if g := u.selected(); g == nil || g.Name != "Big" {
		t.Fatalf("selected %+v, want Big", g)
	}

	press(t, u, "\x1b[6~")
	lines := screen(u, 80, 12)
	if g := u.selected(); g == nil || g.Name != "Big" {
		t.Fatalf("page left Big: %+v", g)
	}
	if strings.Contains(lines[2], "▾") {
		t.Fatalf("header stayed pinned: %q", lines[2])
	}
	if !strings.HasPrefix(lines[2], ">") || !strings.Contains(lines[2], "107") {
		t.Errorf("first visible process = %q, want selected pid 107", lines[2])
	}

	// Up reveals the app row again; another Up leaves it for the app above.
	press(t, u, "k")
	lines = screen(u, 80, 12)
	if g := u.selected(); g == nil || g.Name != "Big" || !strings.Contains(lines[2], "▾") {
		t.Fatalf("k did not reveal Big: %q, selected %+v", lines[2], g)
	}
	press(t, u, "k")
	if g := u.selected(); g == nil || g.Name != "Other" {
		t.Fatalf("k after the header selected %+v, want Other", g)
	}
}
