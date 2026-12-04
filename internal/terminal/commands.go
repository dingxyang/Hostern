package terminal

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dingxyang/localterm/internal/terminal/internal/pty"
	"github.com/dingxyang/localterm/internal/terminal/internal/vt"
)

const commandMarker = "\x1b]633;Hostern;"
const commandHistoryLimit = 128

type commandBlock struct {
	prompt, start, end vt.TrackedCell
	exitCode           int
	includeEnd         bool
}

func (b commandBlock) free() {
	b.prompt.Free()
	b.start.Free()
	b.end.Free()
}

func (b *commandBlock) markEnd(t *vt.Terminal, x, y int) {
	b.end = t.TrackCell(x, y)
	b.includeEnd = t.CursorOnLastCell(x, y)
}

type commandHistory struct {
	pending  []byte
	prompt   vt.TrackedCell
	active   commandBlock
	blocks   []commandBlock
	selected vt.TrackedCell
}

// write passes ordinary output through and observes markers at the cursor
// position where they occur. A marker may be split across PTY reads.
func (h *commandHistory) write(t *vt.Terminal, data []byte) {
	if len(h.pending) > 0 {
		data = append(h.pending, data...)
		h.pending = nil
	}
	for len(data) > 0 {
		i := bytes.Index(data, []byte(commandMarker))
		if i < 0 {
			// Keep only a possible partial introducer at the end of this read.
			for n := min(len(data), len(commandMarker)-1); n > 0; n-- {
				if bytes.Equal(data[len(data)-n:], []byte(commandMarker[:n])) {
					h.pending = bytes.Clone(data[len(data)-n:])
					data = data[:len(data)-n]
					break
				}
			}
			t.Write(data)
			return
		}
		t.Write(data[:i])
		data = data[i:]
		// The integration emits one letter, or D; followed by a status of 0–255.
		const maxPayload = len("D;255\a")
		payload := data[len(commandMarker):min(len(data), len(commandMarker)+maxPayload)]
		if end := bytes.IndexByte(payload, '\a'); end >= 0 {
			h.mark(t, string(payload[:end]))
			data = data[len(commandMarker)+end+1:]
		} else if len(payload) < maxPayload {
			h.pending = bytes.Clone(data)
			return
		} else {
			t.Write(data[:len(commandMarker)])
			data = data[len(commandMarker):]
		}
	}
}

func (h *commandHistory) mark(t *vt.Terminal, marker string) {
	if t.AltScreen() {
		return
	}
	x, y := t.Cursor()
	switch marker {
	case "A":
		h.prompt.Free()
		h.prompt = t.TrackCell(x, y)
	case "C":
		h.active.free()
		h.active = commandBlock{prompt: h.prompt, start: t.TrackCell(x, y)}
		h.prompt = 0
		h.selected = 0
	case "E":
		if h.active.start != 0 && h.active.end == 0 {
			h.active.markEnd(t, x, y)
		}
	default:
		status, ok := strings.CutPrefix(marker, "D;")
		code, err := strconv.Atoi(status)
		if !ok || err != nil || code < 0 || code > 255 || h.active.start == 0 {
			return
		}
		h.active.exitCode = code
		if h.active.end == 0 {
			h.active.markEnd(t, x, y)
		}
		if len(h.blocks) == commandHistoryLimit {
			h.blocks[0].free()
			copy(h.blocks, h.blocks[1:])
			h.blocks = h.blocks[:len(h.blocks)-1]
		}
		h.blocks = append(h.blocks, h.active)
		h.active = commandBlock{}
	}
}

func (b commandBlock) row() (int, bool) {
	if _, row, ok := b.prompt.Position(); ok {
		return row, true
	}
	_, row, ok := b.start.Position()
	return row, ok
}

func (h *commandHistory) clear() {
	h.prompt.Free()
	h.active.free()
	for _, block := range h.blocks {
		block.free()
	}
	*h = commandHistory{}
}

// CommandExitCode reports the exit code of the selected or latest completed command.
func (t *Terminal) CommandExitCode() (int, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if block, ok := t.currentCommand(); ok {
		return block.exitCode, true
	}
	return 0, false
}

// CommandOutput returns the selected or latest completed command's retained output.
func (t *Terminal) CommandOutput() (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if block, ok := t.currentCommand(); ok {
		return t.term.TextBetween(block.start, block.end, block.includeEnd)
	}
	return "", false
}

func (t *Terminal) currentCommand() (commandBlock, bool) {
	h := t.commands
	if h != nil && t.term != nil && !t.term.AltScreen() {
		for i := len(h.blocks) - 1; i >= 0; i-- {
			block := h.blocks[i]
			if h.selected == 0 || h.selected == block.start {
				if _, ok := block.row(); ok {
					return block, true
				}
			}
		}
	}
	return commandBlock{}, false
}

// JumpCommand selects the previous (-1) or next (+1) completed command.
func (t *Terminal) JumpCommand(delta int) (int, bool) {
	if delta != -1 && delta != 1 {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	h := t.commands
	if h == nil || t.term == nil || t.term.AltScreen() {
		return 0, false
	}
	index := len(h.blocks)
	for i, block := range h.blocks {
		if block.start == h.selected {
			index = i
			break
		}
	}
	for i := index + delta; i >= 0 && i < len(h.blocks); i += delta {
		block := h.blocks[i]
		if row, ok := block.row(); ok {
			h.selected = block.start
			t.term.ScrollToRow(row)
			t.redraw()
			return block.exitCode, true
		}
	}
	return 0, false
}

// Zsh reads our temporary .zshenv once, then uses the original directory
// for all the user's startup files and for subshells.
func setupZshIntegration(opts *pty.Options) (func(), bool) {
	dir, err := os.MkdirTemp("", "hostern-zsh-")
	if err != nil {
		return nil, false
	}
	remove := func() { _ = os.RemoveAll(dir) }
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(zshIntegration), 0600); err != nil {
		remove()
		return nil, false
	}
	for _, env := range opts.Env {
		if value, ok := strings.CutPrefix(env, "ZDOTDIR="); ok {
			opts.Env = append(opts.Env, "HOSTERN_ZDOTDIR="+value)
			break
		}
	}
	opts.Env = append(opts.Env, "ZDOTDIR="+dir)
	return remove, true
}

const zshIntegration = `
if (( ${+HOSTERN_ZDOTDIR} )); then
  export ZDOTDIR=$HOSTERN_ZDOTDIR
else
  unset ZDOTDIR
fi
unset HOSTERN_ZDOTDIR
if [[ -r ${ZDOTDIR-$HOME}/.zshenv ]]; then
  source "${ZDOTDIR-$HOME}/.zshenv"
fi
if [[ -o interactive ]]; then
  _hostern_preexec() {
    _hostern_command_running=1
    # Capture the end before Zsh decorates a partial output line.
    if [[ -o promptsp && -o promptcr && ${(t)PROMPT_EOL_MARK} != *readonly* ]]; then
      _hostern_eol_was_set=${+PROMPT_EOL_MARK}
      _hostern_eol_value=${PROMPT_EOL_MARK-}
      _hostern_eol_wrapped=$'%{\033]633;Hostern;E\007%}'${PROMPT_EOL_MARK-'%B%S%#%s%b'}
      PROMPT_EOL_MARK=$_hostern_eol_wrapped
    fi
    builtin printf '\033]633;Hostern;C\007'
  }
  _hostern_precmd() {
    local status_code=$?
    if (( ${+_hostern_command_running} )); then
      unset _hostern_command_running
      if (( ${+_hostern_eol_wrapped} )); then
        if [[ ${PROMPT_EOL_MARK-} == "$_hostern_eol_wrapped" && ${(t)PROMPT_EOL_MARK} != *readonly* ]]; then
          if (( _hostern_eol_was_set )); then
            PROMPT_EOL_MARK=$_hostern_eol_value
          else
            unset PROMPT_EOL_MARK
          fi
        fi
        unset _hostern_eol_wrapped _hostern_eol_value _hostern_eol_was_set
      fi
      builtin printf '\033]633;Hostern;D;%d\007' "$status_code"
    fi
    builtin printf '\033]633;Hostern;A\007'
    return 0
  }
  typeset -ga preexec_functions precmd_functions
  preexec_functions=(_hostern_preexec "${preexec_functions[@]}")
  precmd_functions=(_hostern_precmd "${precmd_functions[@]}")
fi
`
