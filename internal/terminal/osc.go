package terminal

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	oscMaxPayloadBytes = 4096
	osc7501MaxMsgBytes = 2048
	osc7501MaxTitle    = 192
	osc7501MaxApp      = 32
	osc7501MaxKind     = 64
	osc7501MaxID       = 128
	osc7501MaxIDDepth  = 8
	osc7577TimeWindow  = 60 * time.Second
)

// ProgramStatus is an OSC 7501 Program Status Protocol record reported by a
// running program or AI coding agent over the PTY.
type ProgramStatus struct {
	State    string // "idle", "working", "blocked", "done", "error"
	App      string
	Title    string
	Msg      string
	Kind     string
	ID       string
	Progress *int
}

// Clone returns a deep copy of s.
func (s *ProgramStatus) Clone() *ProgramStatus {
	if s == nil {
		return nil
	}
	cp := *s
	if s.Progress != nil {
		v := *s.Progress
		cp.Progress = &v
	}
	return &cp
}

// ProgramResume is an OSC 7577 Program Resume Protocol record reported by a
// local program indicating how to relaunch it after a terminal restart.
type ProgramResume struct {
	PID  int
	Time int64
	Argv []string
	CWD  string
}

// Clone returns a deep copy of r.
func (r *ProgramResume) Clone() *ProgramResume {
	if r == nil {
		return nil
	}
	cp := *r
	if len(r.Argv) > 0 {
		cp.Argv = append([]string(nil), r.Argv...)
	}
	return &cp
}

type oscScanState uint8

const (
	oscIdle oscScanState = iota
	oscEsc
	oscCode
	oscPayload
	oscPayloadEsc
	oscIgnore
	oscIgnoreEsc
)

// oscScanner incrementally extracts OSC 7501 and OSC 7577 payloads from raw
// PTY output chunks without disturbing the underlying VT stream.
type oscScanner struct {
	state   oscScanState
	code    int
	codeLen int
	payload []byte
}

func (s *oscScanner) feed(p []byte, onOSC func(code int, payload string)) {
	for _, b := range p {
		switch s.state {
		case oscIdle:
			if b == 0x1b {
				s.state = oscEsc
			}
		case oscEsc:
			if b == ']' {
				s.state = oscCode
				s.code = 0
				s.codeLen = 0
				s.payload = s.payload[:0]
			} else if b != 0x1b {
				s.state = oscIdle
			}
		case oscCode:
			if b >= '0' && b <= '9' && s.codeLen < 6 {
				s.code = s.code*10 + int(b-'0')
				s.codeLen++
			} else if b == ';' {
				if s.code == 7501 || s.code == 7577 {
					s.state = oscPayload
				} else {
					s.state = oscIgnore
				}
			} else if b == 0x1b {
				s.state = oscEsc
			} else {
				s.state = oscIdle
			}
		case oscPayload:
			switch b {
			case 0x07: // BEL terminates OSC
				onOSC(s.code, string(s.payload))
				s.payload = s.payload[:0]
				s.state = oscIdle
			case 0x1b:
				s.state = oscPayloadEsc
			case 0x18, 0x1a: // CAN / SUB aborts OSC
				s.payload = s.payload[:0]
				s.state = oscIdle
			default:
				if len(s.payload) < oscMaxPayloadBytes {
					s.payload = append(s.payload, b)
				} else {
					s.payload = s.payload[:0]
					s.state = oscIgnore
				}
			}
		case oscPayloadEsc:
			if b == '\\' { // ST terminates OSC
				onOSC(s.code, string(s.payload))
				s.payload = s.payload[:0]
				s.state = oscIdle
			} else if b == ']' {
				// New OSC sequence started without terminating the previous one.
				s.state = oscCode
				s.code = 0
				s.codeLen = 0
				s.payload = s.payload[:0]
			} else {
				s.payload = s.payload[:0]
				s.state = oscIdle
			}
		case oscIgnore:
			switch b {
			case 0x07, 0x18, 0x1a:
				s.state = oscIdle
			case 0x1b:
				s.state = oscIgnoreEsc
			}
		case oscIgnoreEsc:
			if b == '\\' {
				s.state = oscIdle
			} else if b == ']' {
				s.state = oscCode
				s.code = 0
				s.codeLen = 0
				s.payload = s.payload[:0]
			} else if b != 0x1b {
				s.state = oscIdle
			}
		}
	}
}

// parseOSC7501 parses an OSC 7501 Program Status Protocol payload.
// It returns (status, isQuery, ok). When state=clear, status is nil and ok is true.
func parseOSC7501(payload string) (status *ProgramStatus, isQuery bool, ok bool) {
	if payload == "?" {
		return nil, true, true
	}
	if len(payload) == 0 || len(payload) > oscMaxPayloadBytes {
		return nil, false, false
	}
	var st ProgramStatus
	var sawState bool
	for _, part := range strings.Split(payload, ":") {
		if part == "" {
			return nil, false, false
		}
		key, val, found := strings.Cut(part, "=")
		if !found || !isLowerAlpha(key) || !isValidOSCValue(val) {
			return nil, false, false
		}
		switch key {
		case "state":
			switch val {
			case "idle", "working", "blocked", "done", "error", "clear":
				st.State = val
				sawState = true
			default:
				return nil, false, false
			}
		case "app":
			if len(val) > osc7501MaxApp || hasDisallowedControl(val, false) {
				return nil, false, false
			}
			st.App = val
		case "kind":
			if len(val) > osc7501MaxKind || hasDisallowedControl(val, false) {
				return nil, false, false
			}
			st.Kind = val
		case "id":
			if !validOSC7501ID(val) {
				return nil, false, false
			}
			st.ID = val
		case "title":
			decoded, err := decodeOSCBase64(val)
			if err != nil || len(decoded) > osc7501MaxTitle || !utf8.ValidString(decoded) || hasDisallowedControl(decoded, false) {
				return nil, false, false
			}
			st.Title = decoded
		case "msg":
			decoded, err := decodeOSCBase64(val)
			if err != nil || len(decoded) > osc7501MaxMsgBytes || !utf8.ValidString(decoded) || hasDisallowedControl(decoded, true) {
				return nil, false, false
			}
			st.Msg = decoded
		case "progress":
			f, err := strconv.ParseFloat(val, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 100 {
				return nil, false, false
			}
			p := int(math.Round(f))
			st.Progress = &p
		default:
			// Ignore unknown extension keys that passed syntax validation.
		}
	}
	if !sawState {
		return nil, false, false
	}
	if st.State == "clear" {
		return nil, false, true
	}
	return &st, false, true
}

// parseOSC7577 verifies and parses an OSC 7577 Program Resume Protocol payload.
// It returns (resume, ok). When clear=1, resume is nil and ok is true.
func parseOSC7577(payload, token string, now time.Time) (resume *ProgramResume, ok bool) {
	if token == "" || len(payload) == 0 || len(payload) > oscMaxPayloadBytes {
		return nil, false
	}
	idx := strings.LastIndex(payload, ":mac=")
	if idx <= 0 {
		return nil, false
	}
	body := payload[:idx]
	macHex := payload[idx+len(":mac="):]
	if strings.Contains(macHex, ":") || len(macHex) != sha256.Size*2 {
		return nil, false
	}
	gotMAC, err := hex.DecodeString(macHex)
	if err != nil {
		return nil, false
	}
	expected := sha256.Sum256([]byte(body + ":" + token))
	if subtle.ConstantTimeCompare(gotMAC, expected[:]) != 1 {
		return nil, false
	}

	var (
		pid      int
		ts       int64
		sawPID   bool
		sawTime  bool
		clearRec bool
		argv     []string
		cwd      string
	)
	for _, part := range strings.Split(body, ":") {
		if part == "" {
			return nil, false
		}
		key, val, found := strings.Cut(part, "=")
		if !found || !isLowerAlpha(key) {
			return nil, false
		}
		switch key {
		case "pid":
			v, err := strconv.Atoi(val)
			if err != nil || v <= 0 {
				return nil, false
			}
			pid = v
			sawPID = true
		case "time":
			v, err := strconv.ParseInt(val, 10, 64)
			if err != nil || v <= 0 {
				return nil, false
			}
			ts = v
			sawTime = true
		case "clear":
			if val == "1" {
				clearRec = true
			} else if val != "0" {
				return nil, false
			}
		case "argv":
			if val == "" {
				return nil, false
			}
			segs := strings.Split(val, ",")
			args := make([]string, 0, len(segs))
			for _, seg := range segs {
				decoded, err := decodeOSCBase64(seg)
				if err != nil || !utf8.ValidString(decoded) || strings.ContainsRune(decoded, 0) {
					return nil, false
				}
				args = append(args, decoded)
			}
			if len(args) == 0 || args[0] == "" {
				return nil, false
			}
			argv = args
		case "cwd":
			decoded, err := decodeOSCBase64(val)
			if err != nil || !utf8.ValidString(decoded) || strings.ContainsRune(decoded, 0) {
				return nil, false
			}
			cwd = decoded
		}
	}
	if !sawPID || !sawTime {
		return nil, false
	}
	delta := now.Sub(time.Unix(ts, 0))
	if delta < -osc7577TimeWindow || delta > osc7577TimeWindow {
		return nil, false
	}
	if clearRec {
		return nil, true
	}
	if len(argv) == 0 {
		return nil, false
	}
	return &ProgramResume{
		PID:  pid,
		Time: ts,
		Argv: argv,
		CWD:  cwd,
	}, true
}

func generateOSC7577Token() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

func decodeOSCBase64(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if strings.ContainsRune(s, '=') {
		b, err := base64.StdEncoding.DecodeString(s)
		return string(b), err
	}
	b, err := base64.RawStdEncoding.DecodeString(s)
	return string(b), err
}

func isLowerAlpha(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

func isValidOSCValue(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '_', '.', ',', '+', '/', '=', '-':
			continue
		default:
			return false
		}
	}
	return true
}

func validOSC7501ID(s string) bool {
	if s == "" || len(s) > osc7501MaxID || hasDisallowedControl(s, false) {
		return false
	}
	segs := strings.Split(s, "/")
	if len(segs) > osc7501MaxIDDepth {
		return false
	}
	for _, seg := range segs {
		if seg == "" {
			return false
		}
	}
	return true
}

func hasDisallowedControl(s string, allowWhitespace bool) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == 0x7f || b < 0x20 {
			if allowWhitespace && (b == '\t' || b == '\n' || b == '\r') {
				continue
			}
			return true
		}
	}
	return false
}
