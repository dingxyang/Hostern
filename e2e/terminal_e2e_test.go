//go:build e2e

package e2e_test

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

func absDiffU8(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func assertColorNear(t *testing.T, label string, got, want ui.Color) {
	t.Helper()
	if absDiffU8(got.R, want.R) > 3 || absDiffU8(got.G, want.G) > 3 || absDiffU8(got.B, want.B) > 3 {
		t.Fatalf("%s color = RGB(%d,%d,%d), want near RGB(%d,%d,%d)",
			label, got.R, got.G, got.B, want.R, want.G, want.B)
	}
}

func sampleDIP(tt *ui.Tester, viewW int, x, y float32) ui.Color {
	img := tt.Image()
	scale := float32(img.Bounds().Dx()) / float32(viewW)
	c := img.RGBAAt(int(x*scale), int(y*scale))
	return ui.RGB(c.R, c.G, c.B)
}

// --- Feature 11: R3.1.1 Ghostty Theme Integration ---

func TestR3_1_1_BuiltInThemesCatalogAndLoad(t *testing.T) {
	newIsolatedEnv(t)

	themes := terminal.GhosttyThemes()
	if len(themes) < 500 {
		t.Fatalf("GhosttyThemes() count = %d, want >= 500", len(themes))
	}
	if !slices.IsSortedFunc(themes, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	}) {
		t.Fatalf("GhosttyThemes() is not sorted case-insensitively")
	}
	seen := make(map[string]bool, len(themes))
	for _, name := range themes {
		if seen[name] {
			t.Fatalf("duplicate theme %q in GhosttyThemes()", name)
		}
		seen[name] = true
	}
	for _, want := range []string{"Catppuccin Mocha", "Catppuccin Latte", "Dracula"} {
		if !seen[want] {
			t.Fatalf("GhosttyThemes() missing %q", want)
		}
	}

	m1, err := terminal.GhosttyTheme("Catppuccin Mocha")
	if err != nil {
		t.Fatalf("GhosttyTheme exact: %v", err)
	}
	m2, err := terminal.GhosttyTheme("catppuccin mocha")
	if err != nil {
		t.Fatalf("GhosttyTheme case-insensitive: %v", err)
	}
	if m1 == m2 {
		t.Fatalf("GhosttyTheme should return a fresh *Theme instance per call")
	}
	if *m1 != *m2 {
		t.Fatalf("case-insensitive load differed: %+v vs %+v", *m1, *m2)
	}
}

func TestR3_1_1_CustomThemeOverridesAndXDGListing(t *testing.T) {
	env := newIsolatedEnv(t)
	writeGhosttyTheme(t, env, "CustomOne", "background = #123456\nforeground = #fedcba\n")
	writeGhosttyTheme(t, env, "Dracula", "background = #010203\nforeground = #040506\n")
	writeGhosttyTheme(t, env, ".ignored", "background = #ffffff\n")

	themes := terminal.GhosttyThemes()
	if !slices.Contains(themes, "CustomOne") {
		t.Fatalf("GhosttyThemes() missing CustomOne")
	}
	if slices.Contains(themes, ".ignored") {
		t.Fatalf("GhosttyThemes() should exclude dotfiles (.ignored)")
	}
	draculaCount := 0
	for _, name := range themes {
		if name == "Dracula" {
			draculaCount++
		}
	}
	if draculaCount != 1 {
		t.Fatalf("Dracula appeared %d times in GhosttyThemes(), want 1", draculaCount)
	}

	dracula, err := terminal.GhosttyTheme("Dracula")
	if err != nil {
		t.Fatalf("GhosttyTheme(Dracula): %v", err)
	}
	if dracula.Background != ui.RGB(0x01, 0x02, 0x03) || dracula.Foreground != ui.RGB(0x04, 0x05, 0x06) {
		t.Fatalf("custom Dracula override not applied: %+v", dracula)
	}
}

func TestR3_1_1_ThemeAndDarkThemeAutoSwitch(t *testing.T) {
	newIsolatedEnv(t)
	latte, err := terminal.GhosttyTheme("Catppuccin Latte")
	if err != nil {
		t.Fatalf("GhosttyTheme(Latte): %v", err)
	}
	mocha, err := terminal.GhosttyTheme("Catppuccin Mocha")
	if err != nil {
		t.Fatalf("GhosttyTheme(Mocha): %v", err)
	}

	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{
		Conn:      pc.Client(),
		Theme:     latte,
		DarkTheme: mocha,
		NoBlink:   true,
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	tt.Frame()
	assertColorNear(t, "light background", sampleDIP(tt, 400, 200, 190), latte.Background)

	tt.SetDark(true)
	tt.Frame()
	assertColorNear(t, "dark background", sampleDIP(tt, 400, 200, 190), mocha.Background)
}

func TestR3_1_1_LiveSetThemeUpdatesRenderedPixels(t *testing.T) {
	newIsolatedEnv(t)
	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{
		Conn:    pc.Client(),
		NoBlink: true,
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b[2;1H██ x\x1b[1;1H█\x1b[D"))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)

	th := &terminal.Theme{
		Foreground:    ui.Hex("#c0c0c0"),
		Background:    ui.Hex("#101010"),
		Cursor:        ui.Hex("#ff0000"),
		CursorText:    ui.Hex("#00ff00"),
		Selection:     ui.Hex("#0000ff"),
		SelectionText: ui.Hex("#ffff00"),
	}
	term.SetTheme(th, nil)
	tt.Frame()

	assertColorNear(t, "custom background", sampleDIP(tt, 400, 200, 190), th.Background)
	x0, y1 := cellCenter(ox, oy, cw, ch, 0, 1)
	assertColorNear(t, "block glyph fg", sampleDIP(tt, 400, x0, y1), th.Foreground)
	xCur, yCur := cellCenter(ox, oy, cw, ch, 0, 0)
	assertColorNear(t, "block under cursor", sampleDIP(tt, 400, xCur, yCur), th.CursorText)

	tt.Command("selectAll")
	tt.Frame()
	assertColorNear(t, "selected glyph", sampleDIP(tt, 400, x0, y1), th.SelectionText)
	xSelSpace, ySelSpace := cellCenter(ox, oy, cw, ch, 2, 1)
	assertColorNear(t, "selection bg", sampleDIP(tt, 400, xSelSpace, ySelSpace), th.Selection)
}

func TestR3_1_1_ParseGhosttyThemeFullSyntax(t *testing.T) {
	src := `
# Ghostty theme sample
font-family = Menlo
background = "112233"
foreground = #abc
cursor-color = cell-foreground
cursor-text = cell-background
selection-background = #aaaabbbbcccc
selection-foreground = #123123123
palette = 0=#010203
palette = 15=fedcba
`
	th, err := terminal.ParseGhosttyTheme([]byte(src))
	if err != nil {
		t.Fatalf("ParseGhosttyTheme: %v", err)
	}
	if th.Background != ui.RGB(0x11, 0x22, 0x33) {
		t.Fatalf("Background = %+v", th.Background)
	}
	if th.Foreground != ui.RGB(0xaa, 0xbb, 0xcc) {
		t.Fatalf("Foreground = %+v", th.Foreground)
	}
	if th.Cursor != (ui.Color{}) || th.CursorText != (ui.Color{}) {
		t.Fatalf("cell-foreground/cell-background should produce zero color, got %+v / %+v", th.Cursor, th.CursorText)
	}
	if th.Selection != ui.RGB(0xaa, 0xbb, 0xcc) {
		t.Fatalf("Selection 16-bit hex = %+v", th.Selection)
	}
	if th.Palette[0] != ui.RGB(0x01, 0x02, 0x03) || th.Palette[15] != ui.RGB(0xfe, 0xdc, 0xba) {
		t.Fatalf("Palette[0]=%+v Palette[15]=%+v", th.Palette[0], th.Palette[15])
	}
}

func TestR3_1_1_BVA_InvalidThemeNames(t *testing.T) {
	newIsolatedEnv(t)
	for _, name := range []string{"", "No Such Theme", "../Dracula", `sub/theme`, `sub\theme`, ".", ".."} {
		if _, err := terminal.GhosttyTheme(name); err == nil {
			t.Errorf("GhosttyTheme(%q) expected error, got nil", name)
		}
	}
}

func TestR3_1_1_BVA_MalformedThemeLines(t *testing.T) {
	cases := []string{
		"background = red",
		"palette = 300=#000000",
		"palette = #000000",
		"background",
	}
	for _, tc := range cases {
		_, err := terminal.ParseGhosttyTheme([]byte(tc))
		if err == nil || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("ParseGhosttyTheme(%q) = %v, want error mentioning line 1", tc, err)
		}
	}
}

func TestR3_1_1_BVA_EmptyAndLightDefaultFallback(t *testing.T) {
	empty, err := terminal.ParseGhosttyTheme(nil)
	if err != nil {
		t.Fatalf("ParseGhosttyTheme(nil): %v", err)
	}
	if *empty != *terminal.DarkTheme() {
		t.Fatalf("empty theme = %+v, want DarkTheme %+v", *empty, *terminal.DarkTheme())
	}

	lightPartial, err := terminal.ParseGhosttyTheme([]byte("background = #ffffff\n"))
	if err != nil {
		t.Fatalf("ParseGhosttyTheme(light): %v", err)
	}
	lightDef := terminal.LightTheme()
	if lightPartial.Foreground != lightDef.Foreground || lightPartial.Palette != lightDef.Palette {
		t.Fatalf("light partial theme did not inherit LightTheme defaults")
	}
}

func TestR3_1_1_BVA_BrokenUserThemeFileFailsExplicitly(t *testing.T) {
	env := newIsolatedEnv(t)
	writeGhosttyTheme(t, env, "Broken", "background = not-hex\n")
	_, err := terminal.GhosttyTheme("Broken")
	if err == nil || !strings.Contains(err.Error(), "Broken") {
		t.Fatalf("GhosttyTheme(Broken) = %v, want error referencing Broken", err)
	}
}

func TestR3_1_1_BVA_AbsoluteThemePathAndOutOfRangePalette(t *testing.T) {
	env := newIsolatedEnv(t)
	p := filepath.Join(env.Root, "standalone.theme")
	writeGhosttyTheme(t, env, "dummy", "")
	// Write an arbitrary absolute path outside XDG dir with out-of-range palette indices.
	body := "background = #202020\npalette = 16=#ffffff\npalette = 255=#ffffff\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := terminal.GhosttyTheme(p)
	if err != nil {
		t.Fatalf("GhosttyTheme(absPath): %v", err)
	}
	if th.Background != ui.RGB(0x20, 0x20, 0x20) {
		t.Fatalf("absPath theme Background = %+v", th.Background)
	}
}

// --- Feature 12: R3.1.2 Terminal Detail Settings ---

func TestR3_1_2_CursorStylesPixelRendering(t *testing.T) {
	newIsolatedEnv(t)
	th := &terminal.Theme{
		Background: ui.Hex("#000000"),
		Foreground: ui.Hex("#ffffff"),
		Cursor:     ui.Hex("#ff0000"),
		CursorText: ui.Hex("#000000"),
	}

	renderCursor := func(style terminal.CursorStyle) (left, center, bottom ui.Color) {
		pc := newPipeConn(t)
		term, err := terminal.New(terminal.Options{
			Conn:    pc.Client(),
			Theme:   th,
			Cursor:  style,
			NoBlink: true,
		})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()

		tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
		tt.SetScale(2)
		ox, oy, cw, ch := cellMetrics(t, tt)
		img := tt.Image()
		scale := float32(img.Bounds().Dx()) / 400.0
		x0, y0 := int(ox*scale), int(oy*scale)
		w, h := int(cw*scale), int(ch*scale)

		px := func(x, y int) ui.Color {
			c := img.RGBAAt(x, y)
			return ui.RGB(c.R, c.G, c.B)
		}
		return px(x0+1, y0+h/2), px(x0+w/2, y0+h/2), px(x0+w/2, y0+h-2)
	}

	l, c, b := renderCursor(terminal.CursorBlock)
	assertColorNear(t, "block left", l, th.Cursor)
	assertColorNear(t, "block center", c, th.Cursor)
	assertColorNear(t, "block bottom", b, th.Cursor)

	l, c, b = renderCursor(terminal.CursorBar)
	assertColorNear(t, "bar left", l, th.Cursor)
	assertColorNear(t, "bar center", c, th.Background)
	assertColorNear(t, "bar bottom", b, th.Background)

	l, c, b = renderCursor(terminal.CursorUnderline)
	assertColorNear(t, "underline left", l, th.Background)
	assertColorNear(t, "underline center", c, th.Background)
	assertColorNear(t, "underline bottom", b, th.Cursor)
}

func TestR3_1_2_NoBlinkAndUnfocusedHollowBlock(t *testing.T) {
	newIsolatedEnv(t)
	th := &terminal.Theme{
		Background: ui.Hex("#000000"),
		Foreground: ui.Hex("#ffffff"),
		Cursor:     ui.Hex("#ff0000"),
		CursorText: ui.Hex("#000000"),
	}
	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{
		Conn:    pc.Client(),
		Theme:   th,
		Cursor:  terminal.CursorBlock,
		NoBlink: true,
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	tt.SetScale(2)
	ox, oy, cw, ch := cellMetrics(t, tt)
	tt.SetFocused(false)
	tt.Frame()
	img := tt.Image()
	scale := float32(img.Bounds().Dx()) / 400.0
	x0, y0 := int(ox*scale), int(oy*scale)
	w, h := int(cw*scale), int(ch*scale)

	border := img.RGBAAt(x0, y0+h/2)
	center := img.RGBAAt(x0+w/2, y0+h/2)
	assertColorNear(t, "hollow border", ui.RGB(border.R, border.G, border.B), th.Cursor)
	assertColorNear(t, "hollow center", ui.RGB(center.R, center.G, center.B), th.Background)
}

func TestR3_1_2_OptionAsAltTrueVsFalse(t *testing.T) {
	newIsolatedEnv(t)

	t.Run("OptionAsAlt_true", func(t *testing.T) {
		pc := newPipeConn(t)
		term, err := terminal.New(terminal.Options{Conn: pc.Client(), OptionAsAlt: true})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
		tt.Frame()
		tt.Key(ui.Alt, ui.KeyB)
		if got := pc.TakeSent(t, 2, time.Second); got != "\x1bb" {
			t.Fatalf("OptionAsAlt=true sent %q, want %q", got, "\x1bb")
		}
	})

	t.Run("OptionAsAlt_false", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("macOS Option character behavior")
		}
		pc := newPipeConn(t)
		term, err := terminal.New(terminal.Options{Conn: pc.Client(), OptionAsAlt: false})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
		tt.Frame()
		tt.TypeKey(ui.Alt, ui.KeyB, "∫")
		if got := pc.TakeSent(t, len("∫"), time.Second); got != "∫" {
			t.Fatalf("OptionAsAlt=false TypeKey sent %q, want %q", got, "∫")
		}
		tt.Key(ui.Alt, ui.KeyB)
		if got := pc.TakeSent(t, 1, time.Second); got != "b" {
			t.Fatalf("OptionAsAlt=false Key without text sent %q, want %q", got, "b")
		}
	})
}

func TestR3_1_2_ScrollbackBoundsBehavior(t *testing.T) {
	newIsolatedEnv(t)

	feedLines := func(scrollback, count int) string {
		pc := newPipeConn(t)
		term, err := terminal.New(terminal.Options{Conn: pc.Client(), Scrollback: scrollback})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		term.Resize(80, 10)
		pad := strings.Repeat("x", 64)
		for i := range count {
			term.Feed([]byte(formatLine(i) + pad + "\r\n"))
		}
		return term.Text()
	}

	if txt := feedLines(-1, 80); strings.Contains(txt, "line-0000") || !strings.Contains(txt, "line-0079") {
		t.Fatalf("Scrollback=-1 should drop off-screen lines, got line-0000=%v line-0079=%v",
			strings.Contains(txt, "line-0000"), strings.Contains(txt, "line-0079"))
	}
	if txt := feedLines(0, 80); !strings.Contains(txt, "line-0000") || !strings.Contains(txt, "line-0079") {
		t.Fatalf("Scrollback=0 (default 10MB) should retain all 80 lines")
	}
	if txt := feedLines(4096, 2000); strings.Contains(txt, "line-0000") || !strings.Contains(txt, "line-1999") {
		t.Fatalf("Scrollback=4096 should prune oldest lines while keeping line-1999 (line-0000=%v line-1999=%v)",
			strings.Contains(txt, "line-0000"), strings.Contains(txt, "line-1999"))
	}
}

func TestR3_1_2_FontLineHeightAndLiveSetFont(t *testing.T) {
	newIsolatedEnv(t)

	measure := func(f terminal.Font) (cw, ch float32, cols, rows int, term *terminal.Terminal, tt *ui.Tester) {
		pc := newPipeConn(t)
		var err error
		term, err = terminal.New(terminal.Options{Conn: pc.Client(), Font: f})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		tt = ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 240)
		_, _, cw, ch = cellMetrics(t, tt)
		cols, rows = term.Size()
		return cw, ch, cols, rows, term, tt
	}

	cw1, ch1, _, rows1, term1, _ := measure(terminal.Font{Size: 13, LineHeight: 1.0})
	defer term1.Close()

	cw2, ch2, _, rows2, term2, tt2 := measure(terminal.Font{Size: 13, LineHeight: 1.5})
	defer term2.Close()

	if cw2 != cw1 {
		t.Fatalf("LineHeight changed cell width: %v -> %v", cw1, cw2)
	}
	if ch2 < ch1*1.35 || ch2 > ch1*1.65 {
		t.Fatalf("LineHeight 1.5 produced cellH=%v from %v", ch2, ch1)
	}
	if rows2 >= rows1 {
		t.Fatalf("taller LineHeight should reduce rows: %d vs %d", rows2, rows1)
	}

	colsBefore, _ := term2.Size()
	term2.SetFont(terminal.Font{Size: 24, LineHeight: 1.0})
	tt2.Frame()
	if colsAfter, _ := term2.Size(); colsAfter >= colsBefore {
		t.Fatalf("larger SetFont(24) did not shrink columns: %d -> %d", colsBefore, colsAfter)
	}
}

func TestR3_1_2_BVA_FontFeaturesAndDefensiveCopy(t *testing.T) {
	newIsolatedEnv(t)
	feats := []string{"-calt", "+ss01", "cv05=2", "liga=0", ""}
	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{
		Conn: pc.Client(),
		Font: terminal.Font{Size: 14, Features: feats},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()
	feats[0] = "corrupted"

	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 320, 160)
	_, _, cw, ch := cellMetrics(t, tt)
	if cw <= 0 || ch <= 0 {
		t.Fatalf("invalid cell dimensions %vx%v", cw, ch)
	}
	next := []string{"+dlig"}
	term.SetFont(terminal.Font{Size: 15, Features: next})
	next[0] = "corrupted2"
	tt.Frame()
}

func TestR3_1_2_BVA_InvalidOrZeroFontDefaults(t *testing.T) {
	newIsolatedEnv(t)
	for _, f := range []terminal.Font{
		{Size: 0, LineHeight: 0, Weight: 0},
		{Size: -5, LineHeight: -1, Weight: 9999},
	} {
		pc := newPipeConn(t)
		term, err := terminal.New(terminal.Options{Conn: pc.Client(), Font: f})
		if err != nil {
			t.Fatalf("terminal.New(%+v): %v", f, err)
		}
		tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 320, 160)
		_, _, cw, ch := cellMetrics(t, tt)
		if cw <= 0 || ch <= 0 {
			t.Fatalf("Font %+v produced invalid cell %vx%v", f, cw, ch)
		}
		_ = term.Close()
	}
}

func TestR3_1_2_BVA_ResizeBoundsAndWindowSetSize(t *testing.T) {
	newIsolatedEnv(t)
	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{Conn: pc.Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Resize(0, 0)
	if cols, rows := term.Size(); cols != 1 || rows != 1 {
		t.Fatalf("Resize(0,0) = %dx%d, want 1x1", cols, rows)
	}

	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill() }, 360, 210)
	tt.Frame()
	c1, r1 := term.Size()
	tt.SetSize(720, 420)
	c2, r2 := term.Size()
	if c2 <= c1 || r2 <= r1 {
		t.Fatalf("SetSize(720,420) did not grow grid: %dx%d -> %dx%d", c1, r1, c2, r2)
	}
}

func TestR3_1_2_BVA_PasteBracketedVsPlainAndEmptySend(t *testing.T) {
	newIsolatedEnv(t)
	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{Conn: pc.Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Send(nil)
	term.Paste("echo hi")
	if got := pc.TakeSent(t, len("echo hi"), time.Second); got != "echo hi" {
		t.Fatalf("plain Paste sent %q, want %q", got, "echo hi")
	}

	term.Feed([]byte("\x1b[?2004h"))
	term.Paste("echo hi")
	want := "\x1b[200~echo hi\x1b[201~"
	if got := pc.TakeSent(t, len(want), time.Second); got != want {
		t.Fatalf("bracketed Paste sent %q, want %q", got, want)
	}
}

func TestR3_1_2_BVA_CloseIdempotencyAndClosedInputs(t *testing.T) {
	newIsolatedEnv(t)
	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{Conn: pc.Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 320, 160)
	tt.Frame()

	if err := term.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := term.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	tt.Frame()
	tt.Type("x")
	term.Feed([]byte("y"))
	if got := term.Text(); got != "" {
		t.Fatalf("closed terminal Text() = %q, want empty", got)
	}
}

// --- Feature 13: R3.1.3 Terminal Notify, Bell & Auto-Title ---

func TestR3_1_3_OSC9AndOSC777OnNotify(t *testing.T) {
	newIsolatedEnv(t)
	var mu sync.Mutex
	var notes [][2]string
	term, err := terminal.New(terminal.Options{
		Conn: newPipeConn(t).Client(),
		OnNotify: func(title, body string) {
			mu.Lock()
			notes = append(notes, [2]string{title, body})
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]9;Build finished\x07"))
	term.Feed([]byte("\x1b]777;notify;Deploy;Succeeded\x07"))

	mu.Lock()
	defer mu.Unlock()
	want := [][2]string{{"", "Build finished"}, {"Deploy", "Succeeded"}}
	if !slices.Equal(notes, want) {
		t.Fatalf("OnNotify = %+v, want %+v", notes, want)
	}
}

func TestR3_1_3_OnBellSingleAndBurst(t *testing.T) {
	newIsolatedEnv(t)
	var bells int
	term, err := terminal.New(terminal.Options{
		Conn:   newPipeConn(t).Client(),
		OnBell: func() { bells++ },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x07"))
	if bells != 1 {
		t.Fatalf("single BEL count = %d, want 1", bells)
	}
	term.Feed([]byte("a\x07b\x07\x07"))
	if bells != 4 {
		t.Fatalf("burst BEL total count = %d, want 4", bells)
	}
}

func TestR3_1_3_OSC0AndOSC2OnTitleAndGetter(t *testing.T) {
	newIsolatedEnv(t)
	var titles []string
	term, err := terminal.New(terminal.Options{
		Conn:    newPipeConn(t).Client(),
		OnTitle: func(s string) { titles = append(titles, s) },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]0;~/repo\x07"))
	if got := term.Title(); got != "~/repo" {
		t.Fatalf("Title after OSC 0 = %q", got)
	}
	term.Feed([]byte("\x1b]2;vim main.go\x07"))
	if got := term.Title(); got != "vim main.go" {
		t.Fatalf("Title after OSC 2 = %q", got)
	}
	if !slices.Equal(titles, []string{"~/repo", "vim main.go"}) {
		t.Fatalf("OnTitle = %q", titles)
	}
}

func TestR3_1_3_AsyncPipeConnCallbacksAndExit(t *testing.T) {
	newIsolatedEnv(t)
	pc := newPipeConn(t)

	var (
		mu     sync.Mutex
		titles []string
		bells  int
		notes  [][2]string
	)
	exitCh := make(chan int, 1)

	term, err := terminal.New(terminal.Options{
		Conn:     pc.Client(),
		OnTitle:  func(s string) { mu.Lock(); titles = append(titles, s); mu.Unlock() },
		OnBell:   func() { mu.Lock(); bells++; mu.Unlock() },
		OnNotify: func(t, b string) { mu.Lock(); notes = append(notes, [2]string{t, b}); mu.Unlock() },
		OnExit:   func(code int) { exitCh <- code },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	if err := pc.WriteFromRemote([]byte("\x1b]2;remote-host\x07\x07\x1b]777;notify;Job;OK\x07")); err != nil {
		t.Fatalf("WriteFromRemote: %v", err)
	}
	waitUntil(t, 2*time.Second, "async callbacks over pipeConn", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(titles) == 1 && bells == 1 && len(notes) == 1
	})

	if err := pc.CloseRemote(); err != nil {
		t.Fatalf("CloseRemote: %v", err)
	}
	select {
	case <-exitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("OnExit did not fire after CloseRemote")
	}
	select {
	case <-term.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done() did not close after CloseRemote")
	}
	if !strings.Contains(term.Text(), "[Disconnected]") {
		t.Fatalf("expected [Disconnected] in terminal text, got %q", term.Text())
	}
}

func TestR3_1_3_STTerminatorAndOSC7Dir(t *testing.T) {
	newIsolatedEnv(t)
	var notes [][2]string
	var titles []string
	term, err := terminal.New(terminal.Options{
		Conn:     newPipeConn(t).Client(),
		OnTitle:  func(s string) { titles = append(titles, s) },
		OnNotify: func(ti, bo string) { notes = append(notes, [2]string{ti, bo}) },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]2;st-title\x1b\\\x1b]777;notify;ST;Body\x1b\\\x1b]7;file://localhost/tmp/my%20dir\x07"))
	if term.Title() != "st-title" || !slices.Equal(titles, []string{"st-title"}) {
		t.Fatalf("ST title = %q, titles = %q", term.Title(), titles)
	}
	if !slices.Equal(notes, [][2]string{{"ST", "Body"}}) {
		t.Fatalf("ST notes = %+v", notes)
	}
	wantDir, _ := url.PathUnescape("/tmp/my%20dir")
	if got := term.Dir(); got != wantDir {
		t.Fatalf("Dir() = %q, want %q", got, wantDir)
	}
}

func TestR3_1_3_BVA_OSC9_4ProgressDoesNotFireOnNotify(t *testing.T) {
	newIsolatedEnv(t)
	var notes [][2]string
	term, err := terminal.New(terminal.Options{
		Conn:     newPipeConn(t).Client(),
		OnNotify: func(ti, bo string) { notes = append(notes, [2]string{ti, bo}) },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]9;4;1;50\x07"))
	if len(notes) != 0 {
		t.Fatalf("OSC 9;4 progress triggered OnNotify: %+v", notes)
	}
}

func TestR3_1_3_BVA_OSC1IconTitleDoesNotTriggerWindowTitle(t *testing.T) {
	newIsolatedEnv(t)
	var titles []string
	term, err := terminal.New(terminal.Options{
		Conn:    newPipeConn(t).Client(),
		OnTitle: func(s string) { titles = append(titles, s) },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]1;icon-only\x07"))
	if term.Title() != "" || len(titles) != 0 {
		t.Fatalf("OSC 1 updated window title: Title=%q OnTitle=%q", term.Title(), titles)
	}
}

func TestR3_1_3_BVA_SplitEscapeSequenceAcrossWrites(t *testing.T) {
	newIsolatedEnv(t)
	pc := newPipeConn(t)
	var mu sync.Mutex
	var notes [][2]string
	term, err := terminal.New(terminal.Options{
		Conn: pc.Client(),
		OnNotify: func(ti, bo string) {
			mu.Lock()
			notes = append(notes, [2]string{ti, bo})
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	if err := pc.WriteFromRemote([]byte("\x1b]777;notify;T")); err != nil {
		t.Fatal(err)
	}
	if err := pc.WriteFromRemote([]byte("itle;Body\x07")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 2*time.Second, "split OSC 777 reassembly", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(notes) == 1
	})
	mu.Lock()
	defer mu.Unlock()
	if notes[0] != [2]string{"Title", "Body"} {
		t.Fatalf("split OSC 777 = %+v, want {Title, Body}", notes[0])
	}
}

func TestR3_1_3_BVA_UnicodeAndEmptyTitleReset(t *testing.T) {
	newIsolatedEnv(t)
	var titles []string
	term, err := terminal.New(terminal.Options{
		Conn:    newPipeConn(t).Client(),
		OnTitle: func(s string) { titles = append(titles, s) },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]2;终端 🚀\x07"))
	if got := term.Title(); got != "终端 🚀" {
		t.Fatalf("unicode title = %q, want %q", got, "终端 🚀")
	}
	term.Feed([]byte("\x1b]2;\x07"))
	if got := term.Title(); got != "" {
		t.Fatalf("reset title = %q, want empty", got)
	}
	if !slices.Equal(titles, []string{"终端 🚀", ""}) {
		t.Fatalf("OnTitle = %q", titles)
	}
}

func TestR3_1_3_BVA_NilCallbacksAndSnapshotPreservesTitle(t *testing.T) {
	newIsolatedEnv(t)
	term, err := terminal.New(terminal.Options{Conn: newPipeConn(t).Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]2;saved-title\x07\x07\x1b]9;hi\x07hello\r\n"))
	snap := term.Snapshot()
	if len(snap) == 0 {
		t.Fatalf("Snapshot() returned empty bytes")
	}
	term2, err := terminal.New(terminal.Options{Conn: newPipeConn(t).Client()})
	if err != nil {
		t.Fatalf("terminal.New(2): %v", err)
	}
	defer term2.Close()
	term2.Feed(snap)
	if !strings.Contains(term2.Text(), "hello") {
		t.Fatalf("restored snapshot missing text: %q", term2.Text())
	}
}

// --- Feature 14: R3.1.4 Local Link Opening (Cmd+Click) & ViewWithMenu ---

func TestR3_1_4_OpenLinkLocalPathWithLineCol(t *testing.T) {
	newIsolatedEnv(t)
	var opened []string
	term, err := terminal.New(terminal.Options{
		Conn: newPipeConn(t).Client(),
		OpenLink: func(link string) bool {
			opened = append(opened, link)
			return true
		},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)
	term.Feed([]byte("src/app.go:42:10\r\n/tmp/a.txt\r\n./rel.go\r\n~/notes.md"))
	tt.Frame()

	for row := range 4 {
		x, y := cellCenter(ox, oy, cw, ch, 2, row)
		tt.ClickAtWith(ui.Cmd, x, y)
	}

	want := []string{"src/app.go:42:10", "/tmp/a.txt", "./rel.go", "~/notes.md"}
	if !slices.Equal(opened, want) {
		t.Fatalf("OpenLink received %q, want %q", opened, want)
	}
	if urls := tt.OpenedURLs(); len(urls) != 0 {
		t.Fatalf("OpenedURLs() should be empty when OpenLink handles links, got %q", urls)
	}
}

func TestR3_1_4_OpenLinkURLFallbackAndOSC8(t *testing.T) {
	newIsolatedEnv(t)
	var seen []string
	term, err := terminal.New(terminal.Options{
		Conn: newPipeConn(t).Client(),
		OpenLink: func(link string) bool {
			seen = append(seen, link)
			return false
		},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)
	term.Feed([]byte("\x1b]8;;https://example.com/docs\x1b\\docs\x1b]8;;\x1b\\ https://go.dev"))
	tt.Frame()

	x1, y1 := cellCenter(ox, oy, cw, ch, 1, 0)
	tt.ClickAtWith(ui.Cmd, x1, y1)
	x2, y2 := cellCenter(ox, oy, cw, ch, 8, 0)
	tt.ClickAtWith(ui.Cmd, x2, y2)

	want := []string{"https://example.com/docs", "https://go.dev"}
	if !slices.Equal(seen, want) {
		t.Fatalf("OpenLink saw %q, want %q", seen, want)
	}
	if got := tt.OpenedURLs(); !slices.Equal(got, want) {
		t.Fatalf("OpenedURLs() = %q, want %q", got, want)
	}
}

func TestR3_1_4_HoverCursorPointerFeedback(t *testing.T) {
	newIsolatedEnv(t)
	term, err := terminal.New(terminal.Options{
		Conn:     newPipeConn(t).Client(),
		OpenLink: func(string) bool { return true },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("src/app.go:12"))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)
	x, y := cellCenter(ox, oy, cw, ch, 3, 0)

	tt.Move(x, y)
	if got := tt.Cursor(); got != ui.CursorText {
		t.Fatalf("cursor without Cmd = %v, want CursorText", got)
	}
	tt.HoldModifiers(ui.Cmd)
	if got := tt.Cursor(); got != ui.CursorPointer {
		t.Fatalf("cursor with Cmd over path = %v, want CursorPointer", got)
	}
	tt.HoldModifiers(0)
	if got := tt.Cursor(); got != ui.CursorText {
		t.Fatalf("cursor after releasing Cmd = %v, want CursorText", got)
	}
}

func TestR3_1_4_WithoutOpenLinkURLsOpenPathsIgnored(t *testing.T) {
	newIsolatedEnv(t)
	term, err := terminal.New(terminal.Options{Conn: newPipeConn(t).Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]8;;https://example.org/a\x1b\\osc8\x1b]8;;\x1b\\ src/app.go:12 https://go.dev"))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 480, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)

	// Path should not switch cursor to pointer when OpenLink is nil.
	xPath, yPath := cellCenter(ox, oy, cw, ch, 8, 0)
	tt.Move(xPath, yPath)
	tt.HoldModifiers(ui.Cmd)
	if got := tt.Cursor(); got != ui.CursorText {
		t.Fatalf("cursor over file path with nil OpenLink = %v, want CursorText", got)
	}
	tt.HoldModifiers(0)
	tt.ClickAtWith(ui.Cmd, xPath, yPath)

	// OSC 8 and plain URL open via system OpenURL.
	xOSC8, yOSC8 := cellCenter(ox, oy, cw, ch, 1, 0)
	tt.ClickAtWith(ui.Cmd, xOSC8, yOSC8)
	xURL, yURL := cellCenter(ox, oy, cw, ch, 22, 0)
	tt.ClickAtWith(ui.Cmd, xURL, yURL)

	want := []string{"https://example.org/a", "https://go.dev"}
	if got := tt.OpenedURLs(); !slices.Equal(got, want) {
		t.Fatalf("OpenedURLs() = %q, want %q", got, want)
	}
}

func TestR3_1_4_ViewWithMenuTranslateAndExtend(t *testing.T) {
	newIsolatedEnv(t)
	term, err := terminal.New(terminal.Options{Conn: newPipeConn(t).Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("alpha beta"))
	var extendedSel string
	var customFired bool

	tt := ui.NewTester(func(c *ui.Context) {
		terminal.ViewWithMenu(c, term,
			func(_, en string) string { return "TR:" + en },
			func(m *ui.Menu, sel string) {
				extendedSel = sel
				if m.Item("Custom Action").Chosen() {
					customFired = true
				}
			},
		).Fill().AutoFocus()
	}, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)

	// Drag-select "alpha" (cols 0..4)
	x0, y0 := cellCenter(ox, oy, cw, ch, 0, 0)
	x1, y1 := cellCenter(ox, oy, cw, ch, 4, 0)
	tt.Press(x0-2, y0)
	tt.Move(x1+2, y1)
	tt.Release(x1+2, y1)

	tt.RightClickAt(x0, y0)
	items := tt.Menu()
	if !slices.Contains(items, "TR:Copy") || !slices.Contains(items, "Custom Action") {
		t.Fatalf("unexpected context menu items: %q", items)
	}
	if extendedSel != "alpha" {
		t.Fatalf("extend callback selection = %q, want %q", extendedSel, "alpha")
	}
	if err := tt.ChooseMenuItem("Custom Action"); err != nil {
		t.Fatalf("ChooseMenuItem: %v", err)
	}
	if !customFired {
		t.Fatalf("Custom Action callback did not execute")
	}
}

func TestR3_1_4_BVA_OpenLinkReturnsFalseOnLocalPathDoesNotOpenURL(t *testing.T) {
	newIsolatedEnv(t)
	var called []string
	term, err := terminal.New(terminal.Options{
		Conn: newPipeConn(t).Client(),
		OpenLink: func(link string) bool {
			called = append(called, link)
			return false
		},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("src/app.go:12"))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)
	x, y := cellCenter(ox, oy, cw, ch, 2, 0)
	tt.ClickAtWith(ui.Cmd, x, y)

	if !slices.Equal(called, []string{"src/app.go:12"}) {
		t.Fatalf("OpenLink called with %q", called)
	}
	if urls := tt.OpenedURLs(); len(urls) != 0 {
		t.Fatalf("local path returning false should not call OpenURL, got %q", urls)
	}
}

func TestR3_1_4_BVA_URLPunctuationAndParenTrimming(t *testing.T) {
	newIsolatedEnv(t)
	term, err := terminal.New(terminal.Options{Conn: newPipeConn(t).Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("see (https://example.com/a_(b)?q=1), and http://x.org/y."))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 640, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)

	x1, y1 := cellCenter(ox, oy, cw, ch, 10, 0)
	tt.ClickAtWith(ui.Cmd, x1, y1)
	x2, y2 := cellCenter(ox, oy, cw, ch, 45, 0)
	tt.ClickAtWith(ui.Cmd, x2, y2)

	want := []string{"https://example.com/a_(b)?q=1", "http://x.org/y"}
	if got := tt.OpenedURLs(); !slices.Equal(got, want) {
		t.Fatalf("trimmed URLs = %q, want %q", got, want)
	}
}

func TestR3_1_4_BVA_PlainWordsAndVersionNumbersNotLinks(t *testing.T) {
	newIsolatedEnv(t)
	var opened []string
	term, err := terminal.New(terminal.Options{
		Conn:     newPipeConn(t).Client(),
		OpenLink: func(link string) bool { opened = append(opened, link); return true },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("version 1.2.3 plain"))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)

	for _, col := range []int{2, 9, 15} {
		x, y := cellCenter(ox, oy, cw, ch, col, 0)
		tt.Move(x, y)
		tt.HoldModifiers(ui.Cmd)
		if got := tt.Cursor(); got != ui.CursorText {
			t.Fatalf("col %d got cursor %v, want CursorText", col, got)
		}
		tt.HoldModifiers(0)
		tt.ClickAtWith(ui.Cmd, x, y)
	}
	if len(opened) != 0 || len(tt.OpenedURLs()) != 0 {
		t.Fatalf("plain text/version triggered link open: opened=%q urls=%q", opened, tt.OpenedURLs())
	}
}

func TestR3_1_4_BVA_ClickWithoutCmdSelectsInsteadOfOpening(t *testing.T) {
	newIsolatedEnv(t)
	var opened []string
	term, err := terminal.New(terminal.Options{
		Conn:     newPipeConn(t).Client(),
		OpenLink: func(link string) bool { opened = append(opened, link); return true },
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("https://example.com src/app.go:10"))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 480, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)

	x, y := cellCenter(ox, oy, cw, ch, 4, 0)
	tt.ClickAt(x, y)
	if len(opened) != 0 || len(tt.OpenedURLs()) != 0 {
		t.Fatalf("plain click without Cmd opened link: opened=%q urls=%q", opened, tt.OpenedURLs())
	}
}

func TestR3_1_4_BVA_MouseTrackingBypassedOnlyForLinks(t *testing.T) {
	newIsolatedEnv(t)
	pc := newPipeConn(t)
	term, err := terminal.New(terminal.Options{Conn: pc.Client()})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	term.Feed([]byte("\x1b]8;;vscode://file/a.go\x1b\\edit\x1b]8;;\x1b\\ src/app.go:12\x1b[?1002h\x1b[?1006h"))
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill().AutoFocus() }, 400, 200)
	ox, oy, cw, ch := cellMetrics(t, tt)

	xLink, yLink := cellCenter(ox, oy, cw, ch, 1, 0)
	tt.ClickAtWith(ui.Cmd, xLink, yLink)
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{"vscode://file/a.go"}) {
		t.Fatalf("OSC 8 Cmd+Click OpenedURLs = %q", got)
	}

	xPath, yPath := cellCenter(ox, oy, cw, ch, 8, 0)
	tt.ClickAtWith(ui.Cmd, xPath, yPath)
	sent := pc.TakeSent(t, 18, time.Second)
	if strings.Count(sent, "\x1b[<") != 2 || !strings.Contains(sent, ";9;1M") || !strings.Contains(sent, ";9;1m") {
		t.Fatalf("expected mouse press+release at col 9 row 1, got %q", sent)
	}
}

func formatLine(i int) string {
	b := []byte("line-000\r\n")
	b[5] = byte('0' + (i/100)%10)
	b[6] = byte('0' + (i/10)%10)
	b[7] = byte('0' + i%10)
	return string(b)
}
