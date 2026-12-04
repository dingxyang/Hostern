# Hostern (LocalTerm) — Manual macOS GUI Verification Checklist

This checklist covers macOS desktop GUI surfaces that cannot be exercised headlessly by `ui.Tester` or `//go:build e2e` automated tests. Complete all applicable sections before Final release sign-off.

- **Build / Commit Under Test**: `______________________________`
- **macOS Version & Arch**: `______________________________`
- **Reviewer & Date**: `______________________________`

---

## S1. Finder Drag-and-Drop Upload (`ui.Element.DroppedFiles`)
**Requirement**: R3.4.2 | **Target Milestone**: M4 (`sftp_view.go`) | **Baseline Status**: Pending M4 wiring

| ID | Preconditions | Steps | Expected Result | Status | Notes |
|---|---|---|---|---|---|
| S1-01 | Connected SFTP tab open on a writable remote directory; Finder window open alongside Hostern. | Drag a **single regular file** from Finder and drop onto the **Remote** file list pane. | Upload starts immediately in the background queue, progress bar updates, and the file appears in the remote directory with matching size/bytes. | `[ ] Pass  [ ] Fail` | |
| S1-02 | Same as S1-01, with one file whose name already exists on remote. | Drag **multiple files** (including one conflicting filename) from Finder onto the Remote pane. | Non-conflicting files upload cleanly; the conflicting file triggers the overwrite/auto-rename/skip conflict prompt rather than silently overwriting. | `[ ] Pass  [ ] Fail` | |
| S1-03 | Finder contains a nested folder with files and an empty subdirectory. | Drag the **folder** from Finder onto the Remote pane. | Recursive upload creates the remote folder, all nested files, and empty subdirectories without blocking directory navigation. | `[ ] Pass  [ ] Fail` | |
| S1-04 | SFTP tab active alongside a Terminal tab. | Drag a file onto the **Local** SFTP pane or onto the **Terminal** pane. | SFTP Remote upload is NOT erroneously triggered when dropping onto non-remote targets. | `[ ] Pass  [ ] Fail` | |

---

## S2. macOS Notification Center Banners (`mygo.NewNotification`)
**Requirement**: R3.1.3, R3.5.3 | **Target Milestone**: M2 / M4 | **Baseline Status**: Pending M2/M4 wiring

| ID | Preconditions | Steps | Expected Result | Status | Notes |
|---|---|---|---|---|---|
| S2-01 | Hostern `.app` launched; Notifications allowed for Hostern in macOS System Settings; >=2 terminal tabs open (`Tab A` active, `Tab B` in background). | In `Tab B`, run `sleep 2 && printf '\e]777;notify;Build;Succeeded\a'` and keep `Tab A` focused. | After 2s, macOS Notification Center displays a banner (`Build` / `Succeeded`), and `Tab B` shows a lightweight unread/notify badge; switching to `Tab B` clears the badge. | `[ ] Pass  [ ] Fail` | |
| S2-02 | Same setup as S2-01 (`Tab B` in background). | Trigger `printf '\e]9;Job done\a'` and `printf '\a'` in `Tab B` while `Tab A` is active. | `Tab B` shows bell/notification indicator and project sidebar entry (if linked) surfaces the indicator without stealing keyboard focus from `Tab A`. | `[ ] Pass  [ ] Fail` | |
| S2-03 | `Tab B` is currently the **foreground active** tab and Hostern window is key. | Run `printf '\e]777;notify;Ping;Active\a'` directly in `Tab B`. | Redundant OS Notification Center spam is suppressed (or handled per foreground policy) while session remains responsive. | `[ ] Pass  [ ] Fail` | |

---

## S3. Window Position, Size & Fullscreen Persistence (`mygo.WindowOptions.StateKey`)
**Requirement**: R3.2.4 | **Target Milestone**: M2 (`main.go`) | **Baseline Status**: Pending M2 wiring (`StateKey` not yet set)

| ID | Preconditions | Steps | Expected Result | Status | Notes |
|---|---|---|---|---|---|
| S3-01 | Fresh or known `~/Library/Application Support/LocalTerm/window-state.json`. | Move the Hostern window to a non-default screen quadrant, resize it (e.g. `1100x760`), quit via `⌘Q`, and relaunch `Hostern.app`. | `window-state.json` is written on disk and the relaunched window restores the exact position and dimensions. | `[ ] Pass  [ ] Fail` | |
| S3-02 | Window maximized or in macOS native fullscreen. | Quit via `⌘Q` while fullscreen/maximized, then relaunch `Hostern.app`. | Restores maximized/fullscreen state cleanly without toolbar overlap or clipped terminal viewport. | `[ ] Pass  [ ] Fail` | |
| S3-03 | Dual-display setup: window saved on secondary external monitor. | Quit Hostern, disconnect external display (or change display arrangement), then relaunch `Hostern.app`. | Window recovers visibly onto the active primary screen rather than spawning off-screen. | `[ ] Pass  [ ] Fail` | |

---

## S4. Native `NSOpenPanel` Dialogs (`mygo.Dialog.Open`)
**Requirement**: R1.4, R2.1, R3 | **Target Milestone**: Active in M1 (`main.go`, `project_icon.go`) | **Baseline Status**: Wired (verify localization & async safety)

| ID | Preconditions | Steps | Expected Result | Status | Notes |
|---|---|---|---|---|---|
| S4-01 | Open Add/Edit Local Directory form in both **English** and **Simplified Chinese** UI modes. | Click `Browse…` / `浏览…`, select a directory in the macOS `NSOpenPanel` sheet, then repeat and click `Cancel`. | Native sheet attaches to main window (`Parent: a.win`); choosing a directory populates the path and auto-fills blank name; cancelling clears `picking` state without error banners. | `[ ] Pass  [ ] Fail` | |
| S4-02 | Open Project Icon picker for a project entry in both English and Chinese modes. | Click `Choose local icon…` (`png`/`jpg`/`jpeg` filter), test: (a) valid `128x128` PNG, (b) `>8 MiB` image, (c) `>4096px` image, (d) Cancel. | Valid image scales cleanly to `<=64px` icon; oversized/invalid images display localized error matching the active UI language (`connections.go`/`project_icon.go` R1.4); cancel is silent. | `[ ] Pass  [ ] Fail` | |
| S4-03 | Unmounted/slow network volume or iCloud placeholder directory visible in Finder sidebar. | Open directory/icon picker and cancel without selecting slow volume. | Main UI thread never freezes (no `DefaultPath` synchronous stat on unmounted paths). | `[ ] Pass  [ ] Fail` | |

---

## S5. `.app` Packaging, LaunchServices `open`, Single-Instance & Finder `PATH` Probing
**Requirement**: R1.3, R2.4, R3.5.1 | **Target Milestone**: M1 / M4 | **Baseline Status**: Wired in `install-local.sh` & `agents.go` (R2.4 freshness fix in M1)

| ID | Preconditions | Steps | Expected Result | Status | Notes |
|---|---|---|---|---|---|
| S5-01 | Clean `/Applications/Hostern.app` or writable `HOSTERN_INSTALL_DIR`; `codex` or `claude` installed in `~/.local/bin`, `/opt/homebrew/bin`, or `mise`/`nvm` shim. | Run `./scripts/install-local.sh` (and test with a touch/edit to a non-`main.go` file like `settings.go`). | Script builds `darwin/<arch>`, passes freshness check, backs up previous `.app` to `$TMPDIR`, and installs updated `Hostern.app`. | `[ ] Pass  [ ] Fail` | |
| S5-02 | Quit any terminal-launched Hostern so Finder/LaunchServices spawns it with minimal default `PATH` (`/usr/bin:/bin:/usr/sbin:/sbin`). | Launch via Finder double-click or `open /Applications/Hostern.app`, then open the `+` AI Agent menu. | Background login-shell/extended-`PATH` probe discovers installed Agent CLIs (`Codex`, `Claude Code`, M4 configured agents) without freezing the UI thread. | `[ ] Pass  [ ] Fail` | |
| S5-03 | `Hostern.app` already running. | Run `open /Applications/Hostern.app` a second time (or double-click in Finder). | `RequestSingleInstanceLock` + `OnSecondInstance` brings the existing window to front instead of launching a duplicate `.app` process. | `[ ] Pass  [ ] Fail` | |

---

## S6. Visual `AGENTS.md` Tab Bar Compliance Audit
**Requirement**: R4 (`AGENTS.md`) | **Target Milestone**: M1, M2, M4, Final | **Baseline Status**: Active in `view.go`

| ID | Preconditions | Steps | Expected Result | Status | Notes |
|---|---|---|---|---|---|
| S6-01 | Open >=4 terminal/SFTP tabs: 1 active, 1 pinned, 1 custom tab color (`tabColorPicker`), 1 long title causing truncation. | Inspect tab bar across all 4 theme combinations: **Light**, **Dark**, **Ocean**, and **Forest**. | Single-layer compact horizontal bar (`31px` height); active tab identified strictly by crisp bottom underline (`2px`) + high-contrast text. **NO** rounded cards, **NO** capsules/pills, **NO** high-saturation `Selected(true)` background fill inside the tab. | `[ ] Pass  [ ] Fail` | |
| S6-02 | Same tab bar setup. | Slowly hover pointer over an inactive tab's body, then over its `×` close button; repeat on the active tab. | Title and `×` close icon sit on the exact same plane; hovering brightens text/close icon subtly without introducing card/pill borders or shifting layout. | `[ ] Pass  [ ] Fail` | |
| S6-03 | Keyboard focus moved into the tab bar via `Tab` / `Shift+Tab`. | Cycle keyboard focus across tabs and their `×` close buttons. | `FocusVisible()` 1px `theme.Focus` focus indicator renders cleanly without clipping, overlapping adjacent tabs, or reverting to MyGo default saturated selection background. | `[ ] Pass  [ ] Fail` | |

---

## S7. Real `.app` PTY, Retina, Ligatures & `Cmd+Click` End-to-End Smoke
**Requirement**: R3.1.2, R3.1.4, R3.2 | **Target Milestone**: M1–M4 | **Baseline Status**: Core terminal active; `Cmd+Click` & search/splits expand in M2

| ID | Preconditions | Steps | Expected Result | Status | Notes |
|---|---|---|---|---|---|
| S7-01 | Packaged `Hostern.app` running on Retina (2x) display with a ligature-capable monospace font (e.g., JetBrains Mono / Fira Code). | Open local zsh tab, toggle ligatures & `LineHeight` (e.g. `1.0` -> `1.3`), run `vim` and `htop`/`top`, scroll trackpad wheel through >=500 lines of output. | Text renders sharply at 2x DPI; ligatures (`->`, `!==`, `>=`) and line height update cleanly; alternate screen and smooth scrollback operate with zero flicker or input lag. | `[ ] Pass  [ ] Fail` | |
| S7-02 | Terminal displays a local path with line/col (e.g., `e2e/terminal_e2e_test.go:25:1`) and an `https://` URL. | Hold `⌘` and hover over both, then `⌘+Click` each. | Pointer changes to hand (`CursorPointer`) while `⌘` is held over link/path; `⌘+Click` opens the local file in the default editor / Finder and the URL in the default browser. | `[ ] Pass  [ ] Fail` | |

---

## Final Sign-Off

- **All S1–S7 items verified**: `[ ] Yes  [ ] No`
- **Blocking GUI defects found**: `____________________________________________`
- **Reviewer Signature**: `_________________________` **Date**: `______________`
