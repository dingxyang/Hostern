// Package terminal is a terminal for MyGo's native UI: a view that runs a
// shell, or any program, in a pseudo-terminal, with the terminal emulator
// of Ghostty, libghostty-vt, and draws it with package ui.
//
//	term, err := terminal.New(terminal.Options{})
//	...
//	mygo.NewWindow(mygo.WindowOptions{Title: "Terminal", Content: ui.View(func(c ui.Frame) {
//		terminal.View(c, term).Fill()
//	})})
//
// It does what terminals do: colors, styles and Unicode (wide characters,
// emoji, grapheme clusters), the scrollback with reflow on resize, the
// alternate screen of full-screen programs, the keyboard as legacy
// sequences or the Kitty keyboard protocol, mouse reporting, bracketed
// paste, focus reports, synchronized output, hyperlinks (OSC 8), titles,
// the working directory (OSC 7) and the clipboard (OSC 52). Selecting with
// the pointer copies as Ghostty does: a drag selects cells, a double click
// words and a triple click lines; Option (macOS) or Alt drags a rectangle.
//
// libghostty-vt is a native library loaded at run time, with no cgo: `mygo
// build` and `mygo dev` put the build this package binds into the app, and
// programs run without them, as with `go run` and `go test`, download it
// once into the user's cache. See LibraryPath.
package terminal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dingxyang/localterm/internal/terminal/internal/pty"
	"github.com/dingxyang/localterm/internal/terminal/internal/vt"
	"github.com/egoist/mygo/ui"
)

// Options configure a terminal.
type Options struct {
	// InitialCols and InitialRows seed the emulator before a view is laid out.
	InitialCols, InitialRows int
	// Command is the program the terminal runs and its arguments. Empty
	// runs the user's shell as a login shell, as terminal apps do: $SHELL,
	// else /bin/zsh on macOS and /bin/sh elsewhere; PowerShell on Windows.
	Command []string
	// StartupCommand is executed by the default shell when Command is empty.
	// The terminal session ends when that shell exits.
	StartupCommand string
	// Dir is the working directory of the program: the user's home
	// directory when empty.
	Dir string
	// Env adds to the environment of the program, as "KEY=value". The
	// terminal sets TERM=xterm-256color and COLORTERM=truecolor, and LANG
	// to a UTF-8 locale when no locale is set, as when the app starts from
	// the Finder.
	Env []string
	// Conn connects the terminal to something other than a program, such
	// as a remote shell: what the terminal reads from it shows, and what
	// is typed is written to it. Command, Dir and Env are then ignored. A
	// Conn with a method Resize(cols, rows int) error is told the size.
	Conn io.ReadWriteCloser

	// Font is the font of the text: the system's monospaced font at 13
	// DIPs when zero.
	Font Font
	// Theme sets the colors, and DarkTheme those in dark windows when set,
	// as Ghostty's theme = light:…,dark:… does (GhosttyTheme returns
	// Ghostty's themes). Without either, the terminal follows the window's
	// light or dark appearance, with LightTheme and DarkTheme.
	Theme, DarkTheme *Theme
	// Cursor is the shape of the cursor, which programs may change, and
	// NoBlink keeps it from blinking unless a program asks it to.
	Cursor  CursorStyle
	NoBlink bool
	// Scrollback is about how many bytes of output the terminal keeps above
	// the screen: 10 MB when zero, none when negative.
	Scrollback int
	// OptionAsAlt makes Option on macOS the Alt key of programs (Meta),
	// rather than the key that types accented letters and symbols.
	OptionAsAlt bool
	// Transparent leaves the terminal's background undrawn, so that what
	// is under the view shows through, as the window's material or an
	// element's translucent background, as Ghostty's background-opacity
	// does: cells with a background color of their own still draw it.
	// Give the theme the background the view shows on, which the text
	// under a block cursor takes.
	Transparent bool

	// OnTitle, OnExit, OnBell, OnNotify, OnStatus and OnResume run on a
	// goroutine of the terminal when a program sets the title, when the
	// program (or Conn) ends, when it rings the bell, when it asks for a
	// desktop notification (OSC 9, OSC 777), when it reports program status
	// (OSC 7501), and when it reports a verified resume command (OSC 7577).
	// Calls to the terminal are safe in them.
	OnTitle  func(title string)
	OnExit   func(code int)
	OnBell   func()
	OnNotify func(title, body string)
	OnStatus func(status *ProgramStatus)
	OnResume func(resume *ProgramResume)

	// EnableResume injects a per-terminal OSC7577_TOKEN environment variable
	// into local PTYs and accepts authenticated OSC 7577 resume reports.
	EnableResume bool

	// OpenLink takes what a Command+click (Control+click elsewhere)
	// opens: a hyperlink (OSC 8), a URL printed as text, or, only with
	// OpenLink set, a file path printed as text (absolute, ~/, ./ or ../,
	// one with a slash, or a file name with a :line), as printed, a
	// :line:col suffix included; a relative one is the program's, as of
	// Dir. It runs on the main thread and reports whether it opened the
	// link; a hyperlink or a URL it leaves, or every one when it is nil,
	// opens with the system (Context.OpenURL), and a path it leaves does
	// nothing.
	OpenLink func(link string) bool
	// OnPaste sees a paste (Command+V, Control+Shift+V elsewhere, or a
	// Paste menu item) before the program gets it, on the main thread:
	// text is the clipboard's text, empty when it holds none, as with an
	// image. It reports whether it took the paste; a paste taken sends
	// nothing, as when an app uploads the clipboard's files for a remote
	// program and pastes their paths instead.
	OnPaste func(text string) bool
	// OnKey sees a key press before the terminal encodes it, on the main
	// thread, and reports whether it took the key; a key taken sends
	// nothing, neither the text it types nor its release. Unlike a
	// shortcut of an element around the view, which runs with the next
	// frame, it keeps its place among the keys typed after it, as does
	// what it sends with Send. A key that only types text may come as its
	// text alone, as on Linux, which OnKey does not see.
	OnKey func(mods ui.Modifiers, key ui.Key) bool
}

// CursorStyle is the shape of the cursor.
type CursorStyle int

const (
	CursorBlock CursorStyle = iota
	CursorBar
	CursorUnderline
)

// Terminal is a terminal emulator and the program it runs. Its methods are
// safe from any goroutine.
type Terminal struct {
	opts Options
	in   inputQueue

	// mu guards the emulator, which the reader changes and frames read.
	mu      sync.Mutex
	term    *vt.Terminal
	size    gridSize
	events  events
	closed  bool
	clipOut []string // what programs copied, for the view to write
	// src is the program's pseudo-terminal, or Conn: nil until the
	// program starts, from launch, its options.
	src    io.ReadWriteCloser
	proc   *pty.PTY
	launch *pty.Options
	timer  *time.Timer // starts the program when no view does

	srcOnce sync.Once
	srcErr  error
	// connMu guards the size Conn is told, from a goroutine at a time.
	connMu   sync.Mutex
	connSize gridSize
	connBusy bool

	// rmu guards what frames draw from: the render state, which a
	// program's synchronized update (mode 2026) holds.
	rmu       sync.Mutex
	rs        *vt.RenderState
	held      bool
	heldSince time.Time

	draw     atomic.Pointer[func()] // asks for a frame of the view
	done     chan struct{}
	doneOnce sync.Once
	code     atomic.Int64

	// curTheme is the view's theme, for the program's questions; t.mu
	// guards it. v is the view's state, on the main thread.
	compressedActivity uint64
	compressed         bool
	curTheme           *Theme
	searchMatches      []SearchMatch
	searchCurrent      int
	v                  *view

	inputHookMu sync.RWMutex
	inputHook   func(data []byte, pasteText string, isPaste bool)

	logMu   sync.Mutex
	logFile io.WriteCloser
	logPath string

	osc           oscScanner
	resumeToken   string
	programStatus *ProgramStatus
	programResume *ProgramResume
	nowFn         func() time.Time
}

// gridSize is the size of the screen in cells and of a cell in pixels.
type gridSize struct{ cols, rows, cellW, cellH int }

// events are what a program did while the reader wrote its output, for
// the callbacks, which run once the lock is released.
type events struct {
	title         bool
	bells         int
	notify        [][2]string
	statusChanged bool
	status        *ProgramStatus
	resumeChanged bool
	resume        *ProgramResume
}

// New makes a terminal running opts.Command, or connected to opts.Conn.
// The program starts once a view shows the terminal, at the size of the
// view, or half a second later at 80×24 when none does.
func New(opts Options) (*Terminal, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	opts.Font.Features = append([]string(nil), opts.Font.Features...)
	t := &Terminal{opts: opts, done: make(chan struct{})}
	cols, rows := opts.InitialCols, opts.InitialRows
	if cols < 1 || rows < 1 {
		cols, rows = 80, 24
	}
	t.size = gridSize{cols, rows, 8, 16}
	var err error
	t.term, err = vt.NewTerminal(cols, rows, vt.Effects{
		WritePTY:     func(p []byte) { t.in.push(append([]byte(nil), p...)) },
		Bell:         func() { t.events.bells++ },
		TitleChanged: func() { t.events.title = true },
		RenderHold:   t.renderHold,
		Clipboard: func(text string, primary bool) bool {
			if !primary {
				t.clipOut = append(t.clipOut, text)
				t.redraw()
			}
			return !primary
		},
		Size: func() (int, int, int, int) { return t.size.cols, t.size.rows, t.size.cellW, t.size.cellH },
		Dark: func() bool { return t.curTheme == nil || t.curTheme.dark() },
		Notify: func(title, body string) {
			t.events.notify = append(t.events.notify, [2]string{title, body})
		},
	})
	if err != nil {
		return nil, err
	}
	t.term.SetTerminfoName("xterm-256color")
	// Grapheme clusters take the cells of their width, as in Ghostty:
	// emoji with modifiers and joined emoji take two.
	t.term.SetModeDefault(vt.ModeGraphemes, true)
	switch {
	case opts.Scrollback < 0:
		t.term.SetScrollback(0)
	case opts.Scrollback > 0:
		t.term.SetScrollback(opts.Scrollback)
	default:
		t.term.SetScrollback(10 << 20)
	}
	t.term.SetDefaultCursor(vtCursor(opts.Cursor), !opts.NoBlink)
	if t.rs, err = vt.NewRenderState(); err != nil {
		t.term.Free()
		return nil, err
	}
	if opts.Conn != nil {
		t.src = opts.Conn
		t.run()
		return t, nil
	}
	path, args, err := command(opts.Command, opts.StartupCommand)
	if err != nil {
		t.rs.Free()
		t.term.Free()
		return nil, err
	}
	dir := opts.Dir
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	env := append([]string(nil), opts.Env...)
	if opts.EnableResume {
		if tok := generateOSC7577Token(); tok != "" {
			t.resumeToken = tok
			env = append(env, "OSC7577_TOKEN="+tok)
		}
	}
	t.launch = &pty.Options{Path: path, Args: args, Dir: dir, Env: environment(env)}
	if runtime.GOOS == "windows" {
		// ConPTY keeps a screen of its own, which a resize pulling rows
		// back from the scrollback would disagree with.
		t.term.SetResizePullBack(false)
	}
	// The program starts once a view knows the size of the screen, so
	// that it draws its first screen at that size; a terminal no view
	// shows starts after half a second, at 80×24.
	t.mu.Lock()
	t.timer = time.AfterFunc(500*time.Millisecond, func() {
		t.mu.Lock()
		o := t.launch
		t.launch = nil
		t.mu.Unlock()
		t.start(o)
	})
	t.mu.Unlock()
	return t, nil
}

// run reads the output and writes the input of the program, or Conn.
func (t *Terminal) run() {
	go t.read()
	go t.in.run(t.src)
}

// start starts the program of launch, which the caller took, in a
// pseudo-terminal of the screen's size.
func (t *Terminal) start(o *pty.Options) {
	if o == nil {
		return
	}
	t.mu.Lock()
	s := t.size
	t.mu.Unlock()
	o.Cols, o.Rows, o.Width, o.Height = s.cols, s.rows, s.cols*s.cellW, s.rows*s.cellH
	proc, err := pty.Start(*o)
	if err != nil {
		t.write([]byte("\x1b[31m" + err.Error() + "\x1b[0m"))
		t.code.Store(-1)
		t.finish()
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		proc.Close()
		t.finish()
		return
	}
	t.proc, t.src = proc, proc
	if t.size != s {
		// Resized while it started.
		proc.Resize(t.size.cols, t.size.rows, t.size.cols*t.size.cellW, t.size.rows*t.size.cellH)
	}
	t.mu.Unlock()
	go func() {
		code, _ := proc.Wait()
		t.code.Store(int64(code))
		// What the program wrote before exiting is still to be read; then
		// hang up whatever else has the terminal, as terminal apps do.
		select {
		case <-t.done:
		case <-time.After(100 * time.Millisecond):
			proc.Close()
		}
	}()
	t.run()
}

// command returns the program to run and its arguments, with args[0] its
// name: the user's shell as a login shell ("-zsh") when cmd is empty.
func command(cmd []string, startup string) (path string, args []string, err error) {
	if len(cmd) > 0 {
		path, err = exec.LookPath(cmd[0])
		if err != nil {
			return "", nil, err
		}
		return path, cmd, nil
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe", os.Getenv("COMSPEC"), "cmd.exe"} {
			if p, err := exec.LookPath(name); name != "" && err == nil {
				args := []string{name}
				if startup != "" {
					flag := "/c"
					if strings.EqualFold(name, "pwsh.exe") || strings.EqualFold(name, "powershell.exe") {
						flag = "-Command"
					}
					args = append(args, flag, startup)
				}
				return p, args, nil
			}
		}
		return "", nil, errors.New("terminal: no shell found")
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		}
	}
	args = []string{"-" + filepath.Base(shell)}
	if startup != "" {
		args = append(args, "-c", startup)
	}
	return shell, args, nil
}

// environment returns the environment of the program: this process's with
// the terminal's variables and extra.
func environment(extra []string) []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, _ := strings.Cut(kv, "=")
		for i, e := range env {
			if strings.HasPrefix(e, k+"=") {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	set("TERM=xterm-256color")
	set("COLORTERM=truecolor")
	if runtime.GOOS != "windows" && os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		set("LANG=en_US.UTF-8")
	}
	for _, kv := range extra {
		set(kv)
	}
	return env
}

// read processes the program's output until it ends.
func (t *Terminal) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := t.src.Read(buf)
		if n > 0 {
			t.write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	t.ended()
}

// write processes output, then runs the callbacks of what it did.
func (t *Terminal) write(p []byte) {
	t.writeLog(p)
	t.mu.Lock()
	var ev events
	var title string
	if t.term != nil {
		t.scanOSC(p)
		t.term.Write(p)
		ev, t.events = t.events, events{}
		if ev.title {
			title = t.term.Title()
		}
	}
	t.mu.Unlock()
	t.fire(ev, title)
	t.redraw()
}

func (t *Terminal) now() time.Time {
	if t.nowFn != nil {
		return t.nowFn()
	}
	return time.Now()
}

func (t *Terminal) scanOSC(p []byte) {
	t.osc.feed(p, func(code int, payload string) {
		switch code {
		case 7501:
			st, isQuery, ok := parseOSC7501(payload)
			if !ok {
				return
			}
			if isQuery {
				t.in.push([]byte("\x1b]7501;ok\x1b\\"))
				return
			}
			t.programStatus = st.Clone()
			t.events.statusChanged = true
			t.events.status = st.Clone()
		case 7577:
			res, ok := parseOSC7577(payload, t.resumeToken, t.now())
			if !ok {
				return
			}
			t.programResume = res.Clone()
			t.events.resumeChanged = true
			t.events.resume = res.Clone()
		}
	})
}

func (t *Terminal) fire(ev events, title string) {
	o := &t.opts
	if ev.title && o.OnTitle != nil {
		o.OnTitle(title)
	}
	for range ev.bells {
		if o.OnBell != nil {
			o.OnBell()
		}
	}
	for _, n := range ev.notify {
		if o.OnNotify != nil {
			o.OnNotify(n[0], n[1])
		}
	}
	if ev.statusChanged && o.OnStatus != nil {
		o.OnStatus(ev.status.Clone())
	}
	if ev.resumeChanged && o.OnResume != nil {
		o.OnResume(ev.resume.Clone())
	}
}

// ended marks the program ended, once its output did.
func (t *Terminal) ended() {
	_ = t.StopLogging()
	t.closeSrc()
	if t.proc != nil {
		code, _ := t.proc.Wait()
		t.code.Store(int64(code))
	}
	t.mu.Lock()
	if t.term != nil && !t.closed {
		msg := "[Process exited]"
		if code := t.code.Load(); code != 0 {
			msg = fmt.Sprintf("[Process exited with code %d]", code)
		}
		if t.opts.Conn != nil {
			msg = "[Disconnected]"
		}
		if x, _ := t.term.Cursor(); x > 0 {
			msg = "\r\n" + msg
		}
		t.term.Write([]byte("\x1b[0;2m" + msg + "\x1b[0m"))
	}
	t.mu.Unlock()
	t.finish()
}

// finish closes Done and calls OnExit, once.
func (t *Terminal) finish() {
	t.doneOnce.Do(func() {
		close(t.done)
		t.in.close()
		if t.opts.OnExit != nil {
			t.opts.OnExit(int(t.code.Load()))
		}
		t.redraw()
	})
}

// Done is closed once the program exited (or Conn ended).
func (t *Terminal) Done() <-chan struct{} { return t.done }

// ExitCode returns the exit code of the program once it exited: 128 plus
// the signal's number for a program a signal killed, -1 for one that
// could not start.
func (t *Terminal) ExitCode() int { return int(t.code.Load()) }

// Title returns the title the program set (OSC 0, OSC 2).
func (t *Terminal) Title() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return ""
	}
	return t.term.Title()
}

// ProgramStatus returns the latest OSC 7501 status reported by the program, or nil.
func (t *Terminal) ProgramStatus() *ProgramStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.programStatus.Clone()
}

// ProgramResume returns the latest verified OSC 7577 resume record, or nil.
func (t *Terminal) ProgramResume() *ProgramResume {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.programResume.Clone()
}

// Dir returns the working directory the shell reported (OSC 7, which the
// shells of macOS report), or "".
func (t *Terminal) Dir() string {
	t.mu.Lock()
	pwd := ""
	if t.term != nil {
		pwd = t.term.Pwd()
	}
	t.mu.Unlock()
	return fileURLPath(pwd)
}

// ProcessDir returns the operating system's working directory for the
// running PTY process, or "" if it is unavailable.
func (t *Terminal) ProcessDir() string {
	t.mu.Lock()
	proc, closed := t.proc, t.closed
	t.mu.Unlock()
	if closed || proc == nil {
		return ""
	}
	select {
	case <-proc.Exited():
		return ""
	default:
		return proc.WorkingDirectory()
	}
}

// SetFont changes the font, as Options.Font.
// set them, as for zooming.
func (t *Terminal) SetFont(f Font) {
	f.Features = append([]string(nil), f.Features...)
	t.mu.Lock()
	t.opts.Font = f
	t.mu.Unlock()
	t.redraw()
}

// SetTheme changes the colors, as Options.Theme and DarkTheme.
func (t *Terminal) SetTheme(theme, dark *Theme) {
	t.mu.Lock()
	t.opts.Theme, t.opts.DarkTheme = theme, dark
	t.mu.Unlock()
	t.redraw()
}

// SetCursor changes the default cursor shape and blink state.
func (t *Terminal) SetCursor(style CursorStyle, blink bool) {
	t.mu.Lock()
	t.opts.Cursor = style
	t.opts.NoBlink = !blink
	if t.term != nil {
		t.term.SetDefaultCursor(vtCursor(style), blink)
	}
	t.mu.Unlock()
	t.redraw()
}

// SetScrollback changes the scrollback buffer size in bytes (0 or negative disables scrollback).
func (t *Terminal) SetScrollback(bytes int) {
	t.mu.Lock()
	t.opts.Scrollback = bytes
	if t.term != nil {
		if bytes < 0 {
			t.term.SetScrollback(0)
		} else {
			t.term.SetScrollback(bytes)
		}
	}
	t.mu.Unlock()
}

// SetOptionAsAlt changes whether Option acts as Alt/Meta on macOS.
func (t *Terminal) SetOptionAsAlt(enabled bool) {
	t.mu.Lock()
	t.opts.OptionAsAlt = enabled
	t.mu.Unlock()
}

// ScrollToRow scrolls the viewport to show the 0-based physical row.
func (t *Terminal) ScrollToRow(row int) {
	t.mu.Lock()
	if t.term != nil {
		t.term.ScrollToRow(row)
	}
	t.mu.Unlock()
	t.redraw()
}

// Size returns the size of the screen in cells.
func (t *Terminal) Size() (cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.size.cols, t.size.rows
}

// Text returns the text of the screen and its scrollback, with the lines a
// program's long output wrapped joined.
func (t *Terminal) Text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return ""
	}
	return t.term.Text()
}

// SetUserInputHook registers a callback invoked whenever direct user typing or pasting occurs in the view.
func (t *Terminal) SetUserInputHook(fn func(data []byte, pasteText string, isPaste bool)) {
	t.inputHookMu.Lock()
	t.inputHook = fn
	t.inputHookMu.Unlock()
}

func (t *Terminal) notifyUserInput(data []byte, pasteText string, isPaste bool) {
	t.inputHookMu.RLock()
	fn := t.inputHook
	t.inputHookMu.RUnlock()
	if fn != nil {
		var copied []byte
		if len(data) > 0 {
			copied = append([]byte(nil), data...)
		}
		fn(copied, pasteText, isPaste)
	}
}

// StartLogging appends all subsequent terminal output bytes to path.
func (t *Terminal) StartLogging(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("empty log path")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	t.logMu.Lock()
	prev := t.logFile
	t.logFile = f
	t.logPath = path
	t.logMu.Unlock()
	if prev != nil {
		_ = prev.Close()
	}
	return nil
}

// StopLogging closes the active output log file, if any.
func (t *Terminal) StopLogging() error {
	t.logMu.Lock()
	prev := t.logFile
	t.logFile = nil
	t.logPath = ""
	t.logMu.Unlock()
	if prev != nil {
		return prev.Close()
	}
	return nil
}

// LogPath returns the active output log file path, or "" if logging is inactive.
func (t *Terminal) LogPath() string {
	t.logMu.Lock()
	defer t.logMu.Unlock()
	return t.logPath
}

func (t *Terminal) writeLog(p []byte) {
	if len(p) == 0 {
		return
	}
	t.logMu.Lock()
	f := t.logFile
	t.logMu.Unlock()
	if f != nil {
		_, _ = f.Write(p)
	}
}

// Resize sets the size of the screen in cells, for a terminal no view
// shows, as one a server keeps for a session while no window does: a view
// sets the size of the terminal it shows.
func (t *Terminal) Resize(cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resize(gridSize{max(cols, 1), max(rows, 1), t.size.cellW, t.size.cellH})
}

// Snapshot returns what the terminal shows as escape sequences: its
// scrollback and screen with their styles, the cursor and the modes
// programs set. Fed to a new terminal of the same size, it shows the same,
// as a terminal attaching again to a session a server keeps.
func (t *Terminal) Snapshot() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return nil
	}
	return t.term.VT()
}

// Send sends data to the program as if typed.
func (t *Terminal) Send(data []byte) {
	if len(data) > 0 {
		t.in.push(append([]byte(nil), data...))
	}
}

// Paste pastes text, bracketed when the program asks (mode 2004), so that
// it does not run as commands as it would typed.
func (t *Terminal) Paste(text string) {
	t.mu.Lock()
	if t.term == nil {
		t.mu.Unlock()
		return
	}
	data := vt.EncodePaste(text, t.term.Mode(vt.ModeBracketedPaste))
	t.term.ScrollToBottom()
	t.mu.Unlock()
	t.Send(data)
	t.redraw()
}

// Feed shows data as if the program wrote it: text and escape sequences.
func (t *Terminal) Feed(data []byte) { t.write(data) }

// Close closes the terminal: the program is hung up (SIGHUP), or Conn
// closed, and the terminal frees its memory. A view of it then shows
// nothing.
func (t *Terminal) Close() error {
	_ = t.StopLogging()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	src, proc, waiting := t.src, t.proc, t.launch != nil
	t.launch = nil
	if t.timer != nil {
		t.timer.Stop()
	}
	t.mu.Unlock()
	var err error
	switch {
	case src != nil:
		err = t.closeSrc()
	case waiting:
		// The program never started; one starting finishes itself.
		t.code.Store(-1)
		t.finish()
	}
	if proc != nil {
		// A program that ignores the hangup is killed after a moment.
		go func() {
			select {
			case <-proc.Exited():
			case <-time.After(2 * time.Second):
				proc.Kill()
			}
		}()
	}
	t.in.close()
	_ = t.StopLogging()
	// The reader may be writing to the emulator, and a frame drawing it:
	// free it under the locks.
	t.mu.Lock()
	t.rmu.Lock()
	t.term.Free()
	t.term = nil
	t.rs.Free()
	t.rs = nil
	t.rmu.Unlock()
	t.mu.Unlock()
	t.redraw()
	return err
}

// closeSrc closes the program's pseudo-terminal, or Conn, once.
func (t *Terminal) closeSrc() error {
	t.srcOnce.Do(func() { t.srcErr = t.src.Close() })
	return t.srcErr
}

// resizeConn tells Conn the size of the screen, from a goroutine, the
// latest size only once it told the one before.
func (t *Terminal) resizeConn(c interface{ Resize(cols, rows int) error }, s gridSize) {
	t.connMu.Lock()
	defer t.connMu.Unlock()
	t.connSize = s
	if t.connBusy {
		return
	}
	t.connBusy = true
	go func() {
		sent := gridSize{}
		for {
			t.connMu.Lock()
			s := t.connSize
			if s == sent {
				t.connBusy = false
				t.connMu.Unlock()
				return
			}
			t.connMu.Unlock()
			c.Resize(s.cols, s.rows)
			sent = s
		}
	}()
}

// resize sets the size of the screen, from the view; t.mu is held.
func (t *Terminal) resize(s gridSize) {
	if t.term == nil {
		return
	}
	if o := t.launch; o != nil {
		t.launch = nil
		t.timer.Stop()
		defer func() { go t.start(o) }() // at this size
	}
	if s == t.size {
		return
	}
	t.size = s
	t.term.Resize(s.cols, s.rows, s.cellW, s.cellH)
	switch src := t.src.(type) {
	case *pty.PTY:
		src.Resize(s.cols, s.rows, s.cols*s.cellW, s.rows*s.cellH)
	case interface{ Resize(cols, rows int) error }:
		t.resizeConn(src, s)
	}
}

// renderHold starts or ends a program's synchronized update, during which
// frames show the screen as it was when it started; t.mu is held.
func (t *Terminal) renderHold(held bool) {
	t.rmu.Lock()
	if held && t.rs != nil {
		t.rs.Update(t.term)
		t.heldSince = time.Now()
	}
	t.held = held
	t.rmu.Unlock()
}

// redraw asks the view for a frame.
func (t *Terminal) redraw() {
	if f := t.draw.Load(); f != nil {
		(*f)()
	}
}

// fileURLPath returns the path of a file URL, as shells report their
// directory (file://host/path), or s when it is not one.
func fileURLPath(s string) string {
	rest, ok := strings.CutPrefix(s, "file://")
	if !ok {
		return s
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[i:]
	}
	return unescapePath(rest)
}

func unescapePath(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, ok := unhex(s[i+1]); ok {
				if w, ok := unhex(s[i+2]); ok {
					b.WriteByte(v<<4 | w)
					i += 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// inputQueue writes what is typed to the program in order, from a
// goroutine of its own: a program that does not read its input must not
// block the reader, which answers its queries.
type inputQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	queue  [][]byte
	closed bool
}

func (q *inputQueue) init() {
	if q.cond == nil {
		q.cond = sync.NewCond(&q.mu)
	}
}

func (q *inputQueue) push(p []byte) {
	q.mu.Lock()
	q.init()
	if !q.closed {
		q.queue = append(q.queue, p)
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *inputQueue) close() {
	q.mu.Lock()
	q.init()
	q.closed = true
	q.queue = nil
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *inputQueue) run(w io.Writer) {
	for {
		q.mu.Lock()
		q.init()
		for len(q.queue) == 0 && !q.closed {
			q.cond.Wait()
		}
		if q.closed {
			q.mu.Unlock()
			return
		}
		p := q.queue[0]
		q.queue = q.queue[1:]
		q.mu.Unlock()
		if _, err := w.Write(p); err != nil {
			q.close()
			return
		}
	}
}

func vtCursor(s CursorStyle) vt.CursorStyle {
	switch s {
	case CursorBar:
		return vt.CursorBar
	case CursorUnderline:
		return vt.CursorUnderline
	}
	return vt.CursorBlock
}
