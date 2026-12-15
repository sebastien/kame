//go:build linux

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"kame/lang/script"

	"golang.org/x/sys/unix"
)

// openTestTerminal returns a pseudo-terminal pair: the controller the test
// drives and the terminal device given to the child.
func openTestTerminal(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	controller, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo-terminal support: ", err)
	}
	if err := unix.IoctlSetPointerInt(int(controller.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	index, err := unix.IoctlGetInt(int(controller.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	device, err := os.OpenFile("/dev/pts/"+strconv.Itoa(index), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	unix.IoctlSetWinsize(int(device.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 100})
	return controller, device
}

// terminalSession drives the CLI as a session leader on a pseudo-terminal.
type terminalSession struct {
	t       *testing.T
	command *exec.Cmd
	control *os.File
	mu      sync.Mutex
	output  bytes.Buffer
	done    chan error
	changed chan struct{} // signalled after output arrives
}

func startTerminalSession(t *testing.T, binary, directory string, env []string, args ...string) *terminalSession {
	t.Helper()
	return startTerminalSessionAnswering(t, func() string { return "\x1b[1;1R" }, binary, directory, env, args...)
}

// startTerminalSessionAnswering starts a session whose cursor-position
// queries are answered with answer(), which may include typed keys.
func startTerminalSessionAnswering(t *testing.T, answer func() string, binary, directory string, env []string, args ...string) *terminalSession {
	t.Helper()
	controller, device := openTestTerminal(t)
	command := exec.Command(binary, args...)
	historyDir := filepath.Join(directory, ".kash-history")
	if err := os.MkdirAll(historyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	command.Dir, command.Env = directory, append(append(os.Environ(), "TERM=dumb", "KASH_INIT=", "INPUTRC=/dev/null", "KASH_HISTORY="+historyDir+"/history", "XDG_CACHE_HOME="+filepath.Join(directory, ".kash-cache")), env...)
	command.Stdin, command.Stdout, command.Stderr = device, device, device
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	device.Close()
	s := &terminalSession{t: t, command: command, control: controller, done: make(chan error, 1), changed: make(chan struct{}, 1)}
	go func() {
		buffer := make([]byte, 4096)
		for {
			n, err := controller.Read(buffer)
			s.mu.Lock()
			s.output.Write(buffer[:n])
			s.mu.Unlock()
			select {
			case s.changed <- struct{}{}:
			default:
			}
			// Answer cursor-position queries as a terminal emulator would.
			if bytes.Contains(buffer[:n], []byte("\x1b[6n")) {
				controller.WriteString(answer())
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { s.done <- command.Wait() }()
	t.Cleanup(func() {
		command.Process.Kill()
		controller.Close()
		killSession(t, command.Process.Pid)
	})
	return s
}

// killSession kills the processes left in a session, such as background
// completion builds, and waits for them so the test directory can be removed.
func killSession(t *testing.T, sid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var live []int
		entries, _ := os.ReadDir("/proc")
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil {
				continue
			}
			data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
			if err != nil {
				continue
			}
			// The command name may contain spaces; fields resume after its ")".
			fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:]))
			if len(fields) > 3 && fields[0] != "Z" && fields[3] == strconv.Itoa(sid) {
				live = append(live, pid)
			}
		}
		if len(live) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("session %d processes did not exit: %v", sid, live)
			return
		}
		for _, pid := range live {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var terminalControls = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// text is the terminal output without control sequences.
func (s *terminalSession) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return terminalControls.ReplaceAllString(s.output.String(), "")
}

func (s *terminalSession) waitFor(text string) {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(s.text(), text) {
		if time.Now().After(deadline) {
			s.command.Process.Kill()
			s.t.Fatalf("terminal output lacks %q: %q", text, s.text())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *terminalSession) send(text string) {
	s.t.Helper()
	if _, err := s.control.WriteString(text); err != nil {
		s.t.Fatal(err)
	}
}

// waitReading waits until the output ends with the editor's prompt redraw,
// which happens only once it reads keys in raw mode. The redraw of a line
// just accepted also ends with the cursor shown, followed by the newline that
// leaves it; keys sent then reach the cooked terminal, where a typed-ahead
// Ctrl-D becomes a NUL byte instead of end of input.
func (s *terminalSession) waitReading() {
	s.waitReadingAfterSubmission(0)
}

func (s *terminalSession) waitReadingAfterSubmission(before int) {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw := s.raw()
		i := strings.LastIndex(raw, "\x1b[?25h")
		fresh := i >= before && (before == 0 || strings.ContainsRune(raw[before:i], '\n'))
		if fresh && !strings.ContainsAny(raw[i:], "\r\n") && strings.TrimSpace(terminalControls.ReplaceAllString(raw[i:], "")) == "" {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("editor is not reading: %q", s.text())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *terminalSession) raw() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.output.String()
}

// redraw returns only the fresh Ctrl-L frame, not intermediate key redraws.
func (s *terminalSession) redraw() string {
	s.t.Helper()
	s.waitReading()
	before := len(s.raw())
	s.send("\x0c")
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw := s.raw()
		if i := strings.LastIndex(raw[before:], "\x1b[H\x1b[2J"); i >= 0 && strings.HasSuffix(raw, "\x1b[?25h") {
			return raw[before+i:]
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("no completed redraw: %q", raw[before:])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *terminalSession) waitFrame(after int, accept func(string) bool) string {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw := s.raw()[after:]
		if i := strings.LastIndex(raw, "\x1b[?25l"); i >= 0 && strings.HasSuffix(raw, "\x1b[?25h") && accept(raw[i:]) {
			return raw[i:]
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("expected terminal frame: %q", raw)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// finish ends input and returns the session exit status.
func (s *terminalSession) finish() int {
	s.t.Helper()
	// Ctrl-D typed while a command still runs reaches the cooked terminal,
	// whose line discipline consumes it; send it once the editor reads again.
	s.waitReading()
	s.send("\x04")
	select {
	case err := <-s.done:
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		} else if err != nil {
			s.t.Fatal(err)
		}
		return 0
	case <-time.After(10 * time.Second):
		s.command.Process.Kill()
		text := s.text()
		s.t.Fatalf("interactive session did not end; terminal ends %q", text[max(0, len(text)-2000):])
	}
	return -1
}

func TestNativeInteractiveKashPersistentLatency(t *testing.T) {
	s := startTerminalSession(t, nativeCLIBinary(t), t.TempDir(), nil, "do", "run", "-i")
	s.waitFor("kash ")
	measure := func(label string) time.Duration {
		t.Helper()
		s.waitReading()
		before := len(s.raw())
		start := time.Now()
		s.send("(out! (str \"latency-\" \"" + label + "\\n\"))\r")
		marker := []byte("latency-" + label + "\r\n")
		for {
			s.mu.Lock()
			done := bytes.Contains(s.output.Bytes()[before:], marker)
			s.mu.Unlock()
			if done {
				break
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("terminal stopped responding after %s: %q", label, s.text())
			}
			time.Sleep(time.Millisecond)
		}
		return time.Since(start)
	}
	cold := measure("cold")
	// Drain each batch before sending more input. A busy PTY can lose the
	// tail of an unchecked burst when its input queue fills.
	for batch := 1; batch <= 20; batch++ {
		s.waitReading()
		label := strconv.Itoa(batch)
		s.send(strings.Repeat("(nop ())\r", 50) + "(out! (str \"warmup-\" \"" + label + "\\n\"))\r")
		s.waitFor("warmup-" + label + "\r\n")
	}
	warm := measure("after-1000")
	t.Logf("PTY response (1ms polling): cold=%s after 1000 repeated submissions=%s", cold, warm)
	if status := s.finish(); status != 0 {
		t.Fatalf("persistent terminal session exited %d", status)
	}
}

// Interactive Kash on a terminal lends it to foreground commands: they see a
// terminal on every standard stream and own the foreground group, captures
// keep pipes, Ctrl-C reaches only the command, typed-ahead lines run, and
// Kame regains the terminal with its modes unchanged.
func TestNativeInteractiveKashTerminalHandoff(t *testing.T) {
	s := startTerminalSession(t, nativeCLIBinary(t), t.TempDir(), nil, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("sh -c '[ -t 0 ] && [ -t 1 ] && [ -t 2 ] && echo all-terminal-$((40+2))'\r")
	s.waitFor("all-terminal-42")
	s.send("sh -c 'ps -o stat= -p $$ | grep -q + && echo foreground-$((40+2))'\r")
	s.waitFor("foreground-42")
	s.send("def x = $(sh -c '[ -t 1 ] && echo terminal || echo pi''pe')\r")
	s.send("echo captured-$x\r")
	s.waitFor("captured-pipe")
	s.send("sleep 30\r")
	time.Sleep(300 * time.Millisecond)
	s.send("\x03")
	s.send("sh -c 'echo after-interrupt-$((40+2))'\r")
	s.waitFor("after-interrupt-42")
	s.send("sleep 1\r")
	s.send("sh -c 'echo typed-ahead-$((40+2))'\r")
	s.waitFor("typed-ahead-42")
	// Captured lines show the modes; the editor echo shows the unexpanded $(...).
	modes := regexp.MustCompile(`modes-(before|after)=([0-9a-f:]+)`)
	s.send("sh -c 'echo modes-before=$(stty -g)'\r")
	s.send("stty -icanon -echo\r")
	s.send("sh -c 'echo modes-after=$(stty -g)'\r")
	deadline := time.Now().Add(10 * time.Second)
	for len(modes.FindAllString(s.text(), -1)) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if found := modes.FindAllStringSubmatch(s.text(), -1); len(found) != 2 || found[0][2] != found[1][2] {
		t.Fatalf("terminal modes changed across a command: %q", found)
	}
	if status := s.finish(); status != 0 {
		t.Fatalf("interactive session status %d: %q", status, s.text())
	}
	if strings.Contains(s.text(), "RECIPE_FAIL") {
		t.Fatalf("interrupted foreground command reported a failure: %q", s.text())
	}
}

// Ctrl-C at the prompt discards the line and sets status 130; bare kash on a
// terminal starts the REPL.
func TestNativeInteractiveKashPromptInterrupt(t *testing.T) {
	directory := t.TempDir()
	if err := os.Symlink(nativeCLIBinary(t), directory+"/kash"); err != nil {
		t.Fatal(err)
	}
	s := startTerminalSession(t, directory+"/kash", directory, nil)
	s.waitFor("kash ")
	s.send("sh -c 'echo discarded-$((40+2))'")
	time.Sleep(100 * time.Millisecond)
	s.send("\x03")
	s.waitFor("^C")
	if status := s.finish(); status != 130 {
		t.Fatalf("status after interrupt at the prompt = %d: %q", status, s.text())
	}
	if strings.Contains(s.text(), "discarded-42") {
		t.Fatalf("interrupted line ran: %q", s.text())
	}
}

// Each prompt turns off input reports a previous program left on, so mouse,
// focus, and kitty keyboard reports are not echoed or edited as text.
func TestNativeInteractiveKashResetsInputModes(t *testing.T) {
	directory := t.TempDir()
	s := startTerminalSession(t, nativeCLIBinary(t), directory, []string{"TERM=xterm-256color"}, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("printf 'modes-%s\\033[?1000h\\033[?1004h' set\r")
	s.waitFor("modes-set")
	deadline := time.Now().Add(10 * time.Second)
	for raw := s.raw(); !strings.Contains(raw[strings.LastIndex(raw, "modes-set"):], resetInputModes); raw = s.raw() {
		if time.Now().After(deadline) {
			t.Fatalf("no input-mode reset after the command: %q", raw)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status := s.finish(); status != 0 {
		t.Fatalf("status %d: %q", status, s.text())
	}
}

// Keys typed while the editor probes the cursor position are kept even when
// they reach it in the same read as the terminal's answer.
func TestNativeInteractiveKashKeysTypedDuringCursorProbe(t *testing.T) {
	directory := t.TempDir()
	var once sync.Once
	answer := func() string {
		typed := ""
		once.Do(func() { typed = "sh -c 'echo early-$((40+2))'\r" })
		return typed + "\x1b[1;1R"
	}
	s := startTerminalSessionAnswering(t, answer, nativeCLIBinary(t), directory, []string{"TERM=xterm-256color"}, "do", "run", "-i")
	s.waitFor("early-42")
	if status := s.finish(); status != 0 {
		t.Fatalf("status %d: %q", status, s.text())
	}
}

// A failed command's exit is left to the command's own output and the
// status; explain renders the withheld report in full.
func TestNativeInteractiveKashQuietExitAndExplain(t *testing.T) {
	directory := t.TempDir()
	s := startTerminalSession(t, nativeCLIBinary(t), directory, nil, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("explain\r")
	s.waitFor("explain: no failure to explain")
	s.send("sh -c 'echo own-$((40+2)) >&2; exit 3'\r")
	s.waitFor("own-42")
	s.send("sh -c 'echo after-$((1+1))'\r")
	s.waitFor("after-2")
	if strings.Contains(s.text(), "RECIPE_FAIL") {
		t.Fatalf("process exit was reported: %q", s.text())
	}
	s.send("explain\r")
	s.waitFor("error[RECIPE_FAIL]")
	s.waitFor("exited (status 3)")
	if status := s.finish(); status != 0 {
		t.Fatalf("status %d: %q", status, s.text())
	}
}

// Submitted lines are appended to KASH_HISTORY and recalled by a later
// session.
func TestNativeInteractiveKashHistory(t *testing.T) {
	directory := t.TempDir()
	binary := nativeCLIBinary(t)
	s := startTerminalSession(t, binary, directory, nil, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("sh -c 'echo recalled-$((40+2))'\r")
	s.waitFor("recalled-42")
	if status := s.finish(); status != 0 {
		t.Fatalf("first session status %d: %q", status, s.text())
	}
	if data, err := os.ReadFile(filepath.Join(directory, ".kash-history", "history")); err != nil || !strings.HasPrefix(string(data), historyHeader) || !strings.Contains(string(data), "echo recalled-") {
		t.Fatalf("history file: %q %v", data, err)
	}
	s = startTerminalSession(t, binary, directory, nil, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("\x1b[A\r")
	s.waitFor("recalled-42")
	s.finish()
}

// A kash-prompt function draws the prompt from the last status; a failing or
// non-string prompt falls back to the default.
func TestNativeInteractiveKashPromptFunction(t *testing.T) {
	directory := t.TempDir()
	nativeCLIWrite(t, directory+"/init.kash", "def kash-prompt info = (str \"P\" info.status \"-\" info.name \"> \")\n")
	s := startTerminalSession(t, nativeCLIBinary(t), directory, []string{"KASH_INIT=" + directory + "/init.kash"}, "do", "run", "-i")
	name := filepath.Base(directory)
	s.waitFor("P0-" + name + "> ")
	s.send("sh -c 'exit 3'\r")
	s.waitFor("P3-" + name + "> ")
	s.send("def kash-prompt info = (fail! \"prompt-broke\")\r")
	s.waitFor("kash " + name + "> ")
	if strings.Count(s.text(), "prompt-broke") < 2 {
		t.Fatalf("failing prompt was not reported: %q", s.text())
	}
	s.send("def kash-prompt info = 42\r")
	s.send("def kash-prompt info = \"custom> \"\r")
	s.waitFor("\ncustom> ")
	if status := s.finish(); status != 0 {
		t.Fatalf("prompt session status %d: %q", status, s.text())
	}
}

// A kash-rprompt function draws a right prompt from the last status; a
// failing right prompt is reported and leaves none.
func TestNativeInteractiveKashRightPrompt(t *testing.T) {
	directory := t.TempDir()
	nativeCLIWrite(t, directory+"/init.kash", "def kash-prompt info = \"P> \"\ndef kash-rprompt info = (str \"[R\" info.status \"]\")\n")
	s := startTerminalSession(t, nativeCLIBinary(t), directory, []string{"KASH_INIT=" + directory + "/init.kash"}, "do", "run", "-i")
	s.waitFor("[R0]")
	// A narrow terminal hides the right prompt; widening redraws it.
	s.send("abcde")
	s.waitFor("abcde")
	for _, width := range []uint16{10, 100} {
		s.waitReading()
		if err := unix.IoctlSetWinsize(int(s.control.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: width}); err != nil {
			t.Fatal(err)
		}
		frame := s.redraw()
		if got := strings.Contains(frame, "[R0]"); got != (width == 100) {
			t.Fatalf("right prompt at width %d: %q", width, frame)
		}
	}
	s.send("\x15sh -c 'exit 4'\r")
	s.waitFor("[R4]")
	s.send("def kash-rprompt info = (fail! \"rprompt-broke\")\r")
	s.waitFor("rprompt-broke")
	s.send("sh -c 'echo $((40 + 2))x'\r")
	s.waitFor("42x")
	if status := s.finish(); status != 0 {
		t.Fatalf("right prompt session status %d: %q", status, s.text())
	}
}

// Colours take no columns and wide graphemes take their display width.
// The right prompt disappears as input grows and returns after deletion;
// wrapped editing and completion must still submit exactly the typed argv.
func TestNativeInteractiveKashRightPromptUnicodeEditing(t *testing.T) {
	directory := t.TempDir()
	left, right := "\x1b[36m🐢 ▷ \x1b[0m", "\x1b[35m界🧰[R]\x1b[0m"
	nativeCLIWrite(t, directory+"/init.kash", "def kash-prompt info = "+kameString(left)+"\ndef kash-rprompt info = "+kameString(right)+"\n")
	nativeCLIWrite(t, directory+"/unique-prompt-file", "completion-ok\n")
	s := startTerminalSession(t, nativeCLIBinary(t), directory, []string{"KASH_INIT=" + directory + "/init.kash"}, "do", "run", "-i")
	s.waitFor("[R]")
	if err := unix.IoctlSetWinsize(int(s.control.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 40}); err != nil {
		t.Fatal(err)
	}
	s.send("abc")
	s.waitFor("abc")
	if raw := s.redraw(); !strings.Contains(raw, strings.Repeat(" ", 25)+right) {
		t.Fatalf("right prompt did not align by display width: %q", raw)
	}
	s.send(strings.Repeat("a", 27))
	if raw := s.redraw(); strings.Contains(raw, "[R]") {
		t.Fatalf("right prompt overlaps input: %q", raw)
	}
	s.send("\x15")
	if raw := s.redraw(); !strings.Contains(raw, "[R]") {
		t.Fatalf("right prompt did not return after deleting input: %q", raw)
	}
	payload := "界" + strings.Repeat("a", 55) + "END"
	s.send("printf \"RESULT:%s:END\\n\" \"" + payload + "\"\x02\x02X\x05\r")
	s.waitFor("RESULT:界" + strings.Repeat("a", 55) + "ENXD:END")
	s.waitReading()
	s.send("cat unique-prompt-\t\r")
	s.waitFor("completion-ok")
	if status := s.finish(); status != 0 {
		t.Fatalf("Unicode prompt session status %d: %q", status, s.text())
	}
}

func TestNativeInteractiveKashLoginTerminal(t *testing.T) {
	directory := t.TempDir()
	interpreter := filepath.Join(directory, "kash")
	if err := os.Symlink(nativeCLIBinary(t), interpreter); err != nil {
		t.Fatal(err)
	}
	nativeCLIWrite(t, directory+"/profile.kash", "let login-stage = \"profile\"\nset env/LOGIN_STAGE = login-stage\n")
	nativeCLIWrite(t, directory+"/init.kash", "set env/LOGIN_STAGE = join \"-\" [login-stage, \"init\"]\n")
	s := startTerminalSession(t, interpreter, directory, []string{
		"KASH_PROFILE=" + directory + "/profile.kash",
		"KASH_INIT=" + directory + "/init.kash",
	}, "-il")
	s.waitFor("kash ")
	s.send("printenv LOGIN_STAGE\r")
	s.waitFor("profile-init")
	if status := s.finish(); status != 0 {
		t.Fatalf("login session status %d: %q", status, s.text())
	}
}

// Tab completes a unique path and lists ambiguous candidates under their
// group heading.
func TestNativeInteractiveKashCompletion(t *testing.T) {
	directory := t.TempDir()
	nativeCLIWrite(t, directory+"/uniquefile.txt", "completed-content\n")
	nativeCLIWrite(t, directory+"/lista.txt", "")
	nativeCLIWrite(t, directory+"/listb.txt", "")
	s := startTerminalSession(t, nativeCLIBinary(t), directory, nil, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("cat uniq\t\r")
	s.waitFor("completed-content")
	s.send("cat list\t")
	s.waitFor("files")
	s.waitFor("lista.txt  listb.txt")
	s.send("\x03")
	s.waitFor("^C")
	if status := s.finish(); status != 130 {
		t.Fatalf("completion session status %d: %q", status, s.text())
	}
}

// A unique completion is followed by a space, which a typed space replaces;
// a directory is not.
func TestNativeInteractiveKashCompletionSpace(t *testing.T) {
	directory := t.TempDir()
	nativeCLIWrite(t, directory+"/uniquefile.txt", "")
	if err := os.Mkdir(directory+"/subdir", 0o755); err != nil {
		t.Fatal(err)
	}
	s := startTerminalSession(t, nativeCLIBinary(t), directory, nil, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("echo uniq\t")
	s.waitFor("echo uniquefile.txt ")
	s.send(" x sub\t")
	s.waitFor("subdir/")
	s.send("y\r")
	s.waitFor("uniquefile.txt x subdir/y\r\n")
	if status := s.finish(); status != 0 {
		t.Fatalf("completion space session status %d: %q", status, s.text())
	}
}

// Tab completes options and values from a command spec, which a refresh
// caches; Tab never submits the entry.
func TestNativeInteractiveKashSpecCompletion(t *testing.T) {
	directory := t.TempDir()
	nativeCLIWrite(t, directory+"/marker.txt", "")
	for _, dir := range []string{"bin", "config/kash/completions", "man"} {
		if err := os.MkdirAll(filepath.Join(directory, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	nativeCLIWrite(t, directory+"/bin/specdemo", "#!/bin/sh\necho \"specdemo:$*\"\n")
	if err := os.Chmod(directory+"/bin/specdemo", 0o755); err != nil {
		t.Fatal(err)
	}
	nativeCLIWrite(t, directory+"/config/kash/completions/specdemo.usage.kdl", "flag \"--format <f>\" help=\"Output format\" {\n    choices \"json\" \"yaml\"\n}\nflag \"--fast\"\n")
	env := []string{"XDG_CONFIG_HOME=" + directory + "/config", "XDG_DATA_DIRS=/nonexistent", "MANPATH=" + directory + "/man", "PATH=" + directory + "/bin:/usr/bin:/bin"}
	s := startTerminalSession(t, nativeCLIBinary(t), directory, env, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("specdemo --form\t")
	s.waitFor("specdemo --format")
	s.send(" y\t\r")
	s.waitFor("specdemo:--format yaml")
	s.waitReading()
	s.send("specdemo --fa\t--x\r")
	s.waitFor("specdemo:--fast --x")
	s.waitReading()
	s.send("complete --refresh specdemo\r")
	s.waitFor("refreshed 1 command specs")
	s.waitReading()
	s.send("complete --show specdemo\r")
	s.waitFor(filepath.Join(directory, ".kash-cache", "kash", "completions", "specs", "specdemo.usage.kdl"))
	s.waitFor(`flag "--format <f>" help="Output format"`)
	if status := s.finish(); status != 0 {
		t.Fatalf("spec completion session status %d: %q", status, s.text())
	}
}

func TestNativeInteractiveKashOptionHint(t *testing.T) {
	binary := nativeCLIBinary(t)
	directory := t.TempDir()
	bin := filepath.Join(directory, "bin")
	config := filepath.Join(directory, "config")
	man := filepath.Join(directory, "man")
	writeReplTool(t, bin, "specdemo", `printf 'specdemo:%s\n' "$*"`)
	writeReplTool(t, bin, "coldtool", "exit 0")
	specWrite(t, filepath.Join(config, "kash", "completions", "specdemo.usage.kdl"), kashtoolSpec)
	specWrite(t, filepath.Join(man, "man1", "coldtool.1"),
		".SH OPTIONS\n.TP\n\\fB\\-\\-cold\\fR\nA flag from the man page.\n")
	env := []string{"TERM=xterm-256color", "NO_COLOR=1", "XDG_CONFIG_HOME=" + config,
		"XDG_DATA_DIRS=/nonexistent", "MANPATH=" + man, "PATH=" + bin + ":/usr/bin:/bin"}
	s := startTerminalSession(t, binary, directory, env, "do", "run", "-i")
	s.waitFor("kash ")
	s.waitReading()

	const bottom = "\x1b7\x1b[24;1H\x1b[2K"
	const format = "ⓘ -f, --format <format> — Output format · json, text"
	before := len(s.raw())
	s.send("specdemo --fo")
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, bottom+format+"\x1b8")
	})
	before = len(s.raw())
	s.send("\x01") // move the cursor to the start of the line, away from the option
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, bottom+"\x1b8") && !strings.Contains(frame, format)
	})
	before = len(s.raw())
	s.send("\x05")
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, bottom+format+"\x1b8")
	})

	before = len(s.raw())
	s.send("\x15specdemo --\t")
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, "options") && strings.Contains(frame, "--out") &&
			!strings.Contains(frame, bottom+"ⓘ ")
	})
	before = len(s.raw())
	s.send("\x03")
	s.waitReadingAfterSubmission(before)
	before = len(s.raw())
	s.send("specdemo --fo")
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, bottom+format+"\x1b8")
	})

	before = len(s.raw())
	if err := unix.IoctlSetWinsize(int(s.control.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 12, Col: 38}); err != nil {
		t.Fatal(err)
	}
	const resizedBottom = "\x1b7\x1b[12;1H\x1b[2K"
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, resizedBottom+"ⓘ -f, --format") && strings.Contains(frame, "…\x1b8")
	})
	before = len(s.raw())
	s.send("\tt\t\r")
	s.waitFor("specdemo:--format text")
	s.waitReadingAfterSubmission(before)
	if frame := s.redraw(); strings.Contains(frame, "Output format") {
		t.Fatalf("option hint survived submission: %q", frame)
	}

	before = len(s.raw())
	s.send("coldtool --co")
	// No Tab or extra keystrokes: the completed background build wakes the editor.
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, resizedBottom+"ⓘ --cold — A flag from the man page")
	})
	before = len(s.raw())
	s.send("\x03")
	s.waitReadingAfterSubmission(before)
	if raw := s.raw()[before:]; !strings.Contains(raw, resizedBottom+"\x1b8") || !strings.Contains(raw, "^C") {
		t.Fatalf("interrupt did not erase the option hint: %q", raw)
	}
	if status := s.finish(); status != 130 {
		t.Fatalf("option hint session status %d: %q", status, s.text())
	}

	s = startTerminalSession(t, binary, directory, append(env, "NO_COLOR="), "do", "run", "-i")
	s.waitReading()
	before = len(s.raw())
	s.send("specdemo --fo")
	s.waitFrame(before, func(frame string) bool {
		return strings.Contains(frame, bottom+"\x1b[36m"+format+"\x1b[0m\x1b8")
	})
}

func TestNativeInteractiveKashCompletionSeparator(t *testing.T) {
	for _, mode := range []string{"colour", "no-colour", "dumb"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			nativeCLIWrite(t, directory+"/menu-file", "marker-not-in-argv\n")
			nativeCLIWrite(t, directory+"/menu-exec", "")
			if err := os.Chmod(directory+"/menu-exec", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(directory+"/menu-dir", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("menu-file", directory+"/menu-link"); err != nil {
				t.Fatal(err)
			}
			env := []string{"TERM=xterm-256color", "NO_COLOR="}
			glyph := "─"
			if mode == "dumb" {
				env = []string{"TERM=dumb"}
				glyph = "-"
			} else if mode == "no-colour" {
				env = append(env, "NO_COLOR=1")
			}
			s := startTerminalSession(t, nativeCLIBinary(t), directory, env, "do", "run", "-i")
			s.waitFor("kash ")
			s.send("cat menu-\t")
			s.waitFor("menu-link@")
			raw := s.redraw()
			if !strings.Contains(raw, strings.Repeat(glyph, 99)) || !strings.Contains(raw, "menu-dir/") || !strings.Contains(raw, "menu-exec*") {
				t.Fatalf("completion separator/types: %q", raw)
			}
			if mode == "colour" {
				for _, style := range []string{"\x1b[34m", "\x1b[36m", "\x1b[32m", "\x1b[2m"} {
					if !strings.Contains(raw, style) {
						t.Errorf("menu lacks style %q: %q", style, raw)
					}
				}
			} else if strings.Contains(raw, "\x1b[36m") || strings.Contains(raw, "\x1b[32m") {
				t.Fatalf("file-type colours were not disabled: %q", raw)
			}
			before := len(s.raw())
			if err := unix.IoctlSetWinsize(int(s.control.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 40}); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			for !strings.Contains(s.raw()[before:], strings.Repeat(glyph, 39)) && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if raw = s.raw()[before:]; !strings.Contains(raw, strings.Repeat(glyph, 39)) || strings.Contains(raw, strings.Repeat(glyph, 40)) {
				t.Fatalf("separator did not resize: %q", raw)
			}
			before = len(s.raw())
			s.send("\t\t")
			s.waitFrame(before, func(raw string) bool { return strings.Contains(raw, "\x1b[39;49;7m") })
			before = len(s.raw())
			s.send("\x15")
			s.waitFrame(before, func(raw string) bool {
				return !strings.Contains(raw, glyph+glyph) && !strings.Contains(raw, "menu-")
			})
			s.send("\x15cat menu-l\t\r")
			s.waitFor("marker-not-in-argv")
			if status := s.finish(); status != 0 {
				t.Fatalf("completion session status %d: %q", status, s.text())
			}
		})
	}
}

// runOnTerminal runs the CLI as a session leader on a fresh pseudo-terminal
// and returns its exit status and terminal output.
func runOnTerminal(t *testing.T, directory string, args ...string) (int, string) {
	t.Helper()
	binary := nativeCLIBinary(t)
	controller, device := openTestTerminal(t)
	defer controller.Close()
	command := exec.Command(binary, args...)
	command.Dir, command.Env = directory, append(os.Environ(), "TERM=dumb", "XDG_CACHE_HOME="+filepath.Join(directory, ".kash-cache"))
	command.Stdin, command.Stdout, command.Stderr = device, device, device
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	device.Close()
	t.Cleanup(func() { killSession(t, command.Process.Pid) })
	output := &bytes.Buffer{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 4096)
		for {
			n, err := controller.Read(buffer)
			output.Write(buffer[:n])
			if err != nil {
				return
			}
		}
	}()
	waited := make(chan error, 1)
	go func() { waited <- command.Wait() }()
	var err error
	select {
	case err = <-waited:
	case <-time.After(20 * time.Second):
		command.Process.Kill()
		t.Fatalf("terminal run did not finish: %q", output.String())
	}
	<-done
	status := 0
	if exit, ok := err.(*exec.ExitError); ok {
		status = exit.ExitCode()
	}
	return status, output.String()
}

// Rule metadata lends the terminal to foreground recipe commands (051):
// all of them by default, only explicit stages once any stage selects it,
// never to captures; foreground is separate; authorization is checked.
func TestNativeRecipeTerminalHandoff(t *testing.T) {
	directory := t.TempDir()
	nativeCLIWrite(t, directory+"/Kamefile", `SHELL = kash

task handoff ; {tty: true, foreground: true}
	sh -c '[ -t 0 ] && [ -t 1 ] && [ -t 2 ] && echo all-terminal-$((40+2))'
	sh -c 'ps -o stat= -p $$ | grep -q + && echo foreground-$((40+2))'
	def x = $(sh -c '[ -t 1 ] && echo terminal || echo pi''pe')
	echo captured-$x

task selective ; {tty: true, foreground: true}
	sh -c '[ -t 1 ] && echo first-terminal || echo first-pi''pe'
	tty: true sh -c '[ -t 1 ] && echo second-terminal || echo second-pipe'

task background ; {tty: true}
	sh -c '[ -t 1 ] && echo attached-$((40+2))'
	sh -c 'ps -o stat= -p $$ | grep -q + && echo fore''ground || echo background-$((40+2))'

task denied
	tty: true sh -c 'true'

task capture ; {tty: true}
	echo $(tty: true sh -c 'true')

task invalid ; {foreground: true}
	true
`)
	for _, check := range []struct{ target, want string }{
		{"handoff", "all-terminal-42"}, {"handoff", "foreground-42"}, {"handoff", "captured-pipe"},
		{"selective", "first-pipe"}, {"selective", "second-terminal"},
		{"background", "attached-42"}, {"background", "background-42"},
	} {
		status, output := runOnTerminal(t, directory, check.target)
		if status != 0 || !strings.Contains(output, check.want) {
			t.Fatalf("%s: status=%d, want %q in %q", check.target, status, check.want, output)
		}
	}
	for _, check := range []struct{ target, code string }{
		{"denied", "CAP_DENIED"}, {"capture", "EXPR_INVALID"}, {"invalid", "EXPR_INVALID"}, {"handoff", "HOST_FAIL"},
	} {
		var out, errOut bytes.Buffer
		command := exec.Command(nativeCLIBinary(t), check.target)
		command.Dir, command.Stdout, command.Stderr = directory, &out, &errOut
		// A new session has no controlling terminal: handoff cannot fall back.
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := command.Run(); err == nil || !strings.Contains(errOut.String()+out.String(), check.code) {
			t.Fatalf("%s: want %s, err=%v output=%q", check.target, check.code, err, errOut.String()+out.String())
		}
	}
}

func TestNativeRecipeTerminalRestoresForegroundGroup(t *testing.T) {
	for _, test := range []struct {
		name        string
		commandExit int
		timeout     string
		diagnostic  string
		cancel      bool
	}{
		{name: "success"},
		{name: "failure", commandExit: 9, diagnostic: "process exited (status 9)"},
		{name: "timeout", timeout: "timeout: 2 ", diagnostic: "RECIPE_TIMEOUT"},
		{name: "cancellation", diagnostic: "EXEC_CANCELLED", cancel: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			nativeCLIWrite(t, filepath.Join(directory, "Kamefile"), `task default ; {tty: true, foreground: true}
	defer sh -c 'echo $$ > cleanup.pid; while [ ! -f release-cleanup ]; do sleep 0.01; done'
	`+test.timeout+`sh -c 'echo $$ > command.pid; while [ ! -f release-command ]; do sleep 0.01; done; exit `+strconv.Itoa(test.commandExit)+`'
`)
			s := startTerminalSession(t, nativeCLIBinary(t), directory, nil, "default")
			t.Cleanup(func() {
				os.WriteFile(filepath.Join(directory, "release-command"), nil, 0o600)
				os.WriteFile(filepath.Join(directory, "release-cleanup"), nil, 0o600)
			})
			child := s.readPID(filepath.Join(directory, "command.pid"))
			checkForeground := func(want int) {
				t.Helper()
				group, err := unix.IoctlGetInt(int(s.control.Fd()), unix.TIOCGPGRP)
				if err != nil || group != want {
					t.Fatalf("terminal foreground group = %d, want %d: %v", group, want, err)
				}
			}
			checkForeground(child)
			if test.cancel {
				if err := s.command.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			} else if test.timeout == "" {
				nativeCLIWrite(t, filepath.Join(directory, "release-command"), "")
			}
			s.readPID(filepath.Join(directory, "cleanup.pid"))
			checkForeground(s.command.Process.Pid)
			if state := processStateOf(child); state != "" {
				t.Fatalf("foreground child %d was still in state %q during cleanup", child, state)
			}
			nativeCLIWrite(t, filepath.Join(directory, "release-cleanup"), "")
			wantStatus := 0
			if test.diagnostic != "" {
				wantStatus = 1
				s.waitFor(test.diagnostic)
			}
			select {
			case err := <-s.done:
				status := 0
				if exit, ok := err.(*exec.ExitError); ok {
					status = exit.ExitCode()
				} else if err != nil {
					t.Fatal(err)
				}
				if status != wantStatus {
					t.Fatalf("recipe exited %d, want %d: %q", status, wantStatus, s.text())
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("recipe did not exit: %q", s.text())
			}
		})
	}
}

// On a color terminal, entries are highlighted and unknown commands marked;
// Tab indents a block body and Enter on a blank line submits the block.
func TestNativeInteractiveKashHighlightingAndBlocks(t *testing.T) {
	s := startTerminalSession(t, nativeCLIBinary(t), t.TempDir(), []string{"TERM=xterm-256color", "NO_COLOR="}, "do", "run", "-i")
	s.waitFor("kash ")
	s.send("nosuchcommand-kash 'arg'")
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(s.raw(), "\x1b[1;31mnosuchcommand-kash\x1b[0m \x1b[33m'arg'\x1b[0m") {
		if time.Now().After(deadline) {
			t.Fatalf("unknown command not highlighted: %q", s.raw())
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.send("\x03")
	s.waitFor("^C")
	s.send("def f ()\r\tsh -c 'echo block-$((40+2))'\r\r(f ())\r")
	s.waitFor("block-42")
	if status := s.finish(); status != 0 {
		t.Fatalf("highlighting session status %d: %q", status, s.text())
	}
}

// Highlighting uses session state taken before each entry: a PATH change, an
// alias, and a directory change from the previous entry are all seen.
func TestNativeInteractiveKashHighlightingFollowsSession(t *testing.T) {
	directory := t.TempDir()
	writeReplTool(t, filepath.Join(directory, "bin"), "snapshot-tool", "exit 0")
	s := startTerminalSession(t, nativeCLIBinary(t), directory, []string{"TERM=xterm-256color", "NO_COLOR="}, "do", "run", "-i")
	s.waitFor("kash ")
	ready := kashLatencyShell("").ready
	// entry sends keys that end at a fresh prompt.
	entry := func(keys string) {
		t.Helper()
		before := len(s.raw())
		s.send(keys)
		s.await(before, ready)
	}
	styled := func(word, style string) {
		t.Helper()
		before := len(s.raw())
		s.send(word)
		s.waitFrame(before, func(frame string) bool { return strings.Contains(frame, "\x1b["+style+"m"+word+"\x1b[0m") })
		entry("\x03")
	}
	s.waitReading()
	styled("snapshot-tool", replUnknownCommandStyle)
	styled("snapshot-alias", replUnknownCommandStyle)
	styled("./snapshot-tool", replUnknownCommandStyle)
	known := replTokenStyles[script.KashTokenCommand]
	entry("set env/PATH = " + kameString(filepath.Join(directory, "bin")+":"+os.Getenv("PATH")) + "\r")
	styled("snapshot-tool", known)
	entry("alias snapshot-alias = [\"true\"]\r")
	styled("snapshot-alias", known)
	entry("cd bin\r")
	styled("./snapshot-tool", known)
	// The last entry was interrupted.
	if status := s.finish(); status != 130 {
		t.Fatalf("highlighting session status %d: %q", status, s.text())
	}
}

// A bracketed paste is inserted whole: its line breaks do not submit it, and
// Enter then runs the pasted entry.
func TestNativeInteractiveKashBracketedPaste(t *testing.T) {
	s := startTerminalSession(t, nativeCLIBinary(t), t.TempDir(), []string{"TERM=xterm-256color"}, "do", "run", "-i")
	s.waitFor("kash ")
	if !strings.Contains(s.raw(), "\x1b[?2004h") {
		t.Fatalf("bracketed paste was not enabled: %q", s.raw())
	}
	s.waitReading()
	before := len(s.raw())
	s.send("\x1b[200~echo pasted-one\recho pasted-two\x1b[201~")
	s.waitFrame(before, func(frame string) bool { return strings.Contains(stripControls(frame), "echo pasted-two") })
	time.Sleep(200 * time.Millisecond)
	if text := s.text(); strings.Contains(text, "\npasted-one") {
		t.Fatalf("pasted line break submitted the entry: %q", text)
	}
	s.send("\r")
	s.waitFor("\npasted-one\r\n")
	s.waitFor("\npasted-two\r\n")
	if status := s.finish(); status != 0 {
		t.Fatalf("paste session status %d: %q", status, s.text())
	}
}

// NO_COLOR and TERM=dumb disable highlighting; the entry still runs.
func TestNativeInteractiveKashHighlightingDisabled(t *testing.T) {
	for _, env := range [][]string{{"TERM=xterm-256color", "NO_COLOR=1"}, {"TERM=dumb", "NO_COLOR="}} {
		t.Run(env[0]+","+env[1], func(t *testing.T) {
			s := startTerminalSession(t, nativeCLIBinary(t), t.TempDir(), env, "do", "run", "-i")
			s.waitFor("kash ")
			s.send("sh -c 'echo plain-$((40+2))'\r")
			s.waitFor("plain-42")
			if strings.Contains(s.raw(), "\x1b[1;32m") || strings.Contains(s.raw(), "\x1b[33m") {
				t.Fatalf("highlighting was not disabled: %q", s.raw())
			}
			if status := s.finish(); status != 0 {
				t.Fatalf("session status %d: %q", status, s.text())
			}
		})
	}
}

// The editor reads $INPUTRC with the application name kash: a `$if kash`
// section selecting vi bindings applies, so Escape enters command mode.
func TestNativeInteractiveKashInputrcViMode(t *testing.T) {
	directory := t.TempDir()
	nativeCLIWrite(t, directory+"/inputrc", "$if kash\nset editing-mode vi\n$endif\n$if other\nset editing-mode emacs\n$endif\n")
	s := startTerminalSession(t, nativeCLIBinary(t), directory, []string{"INPUTRC=" + directory + "/inputrc"}, "do", "run", "-i")
	s.waitFor("kash ")
	// Command mode: 0 to line start, w to the next word, x deletes its first
	// character. Emacs bindings would insert the letters instead.
	s.send("echo xvi-mode")
	time.Sleep(100 * time.Millisecond)
	s.send("\x1b")
	time.Sleep(100 * time.Millisecond)
	s.send("0wx\r")
	s.waitFor("\nvi-mode")
	if status := s.finish(); status != 0 {
		t.Fatalf("vi session status %d: %q", status, s.text())
	}
}
