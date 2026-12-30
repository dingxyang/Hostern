package terminal

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

func signOSC7577(body, token string) string {
	sum := sha256.Sum256([]byte(body + ":" + token))
	return body + ":mac=" + hex.EncodeToString(sum[:])
}

func TestOSCScannerChunked(t *testing.T) {
	msg := base64.StdEncoding.EncodeToString([]byte("Approve tool call?"))
	raw := "hello \x1b]0;ignored title\x07 world \x1b]7501;state=blocked:kind=permission:app=claude:msg=" + msg + "\x1b\\ trailing \x1b]7501;state=done\x07"

	var sc oscScanner
	var got []struct {
		code    int
		payload string
	}
	// Feed 1 byte at a time to verify chunk-boundary resilience.
	for i := 0; i < len(raw); i++ {
		sc.feed([]byte{raw[i]}, func(code int, payload string) {
			got = append(got, struct {
				code    int
				payload string
			}{code, payload})
		})
	}
	if len(got) != 2 {
		t.Fatalf("got %d OSC events, want 2: %+v", len(got), got)
	}
	if got[0].code != 7501 || !strings.Contains(got[0].payload, "state=blocked") {
		t.Fatalf("unexpected first event: %+v", got[0])
	}
	if got[1].code != 7501 || got[1].payload != "state=done" {
		t.Fatalf("unexpected second event: %+v", got[1])
	}
}

func TestOSCScannerOverflowDiscarded(t *testing.T) {
	huge := "\x1b]7501;state=working:msg=" + strings.Repeat("A", oscMaxPayloadBytes+100) + "\x1b\\\x1b]7501;state=done\x1b\\"
	var sc oscScanner
	var got []string
	sc.feed([]byte(huge), func(code int, payload string) {
		got = append(got, payload)
	})
	if len(got) != 1 || got[0] != "state=done" {
		t.Fatalf("expected overflowed sequence to be discarded and next kept, got %+v", got)
	}
}

func TestParseOSC7501(t *testing.T) {
	t.Run("query", func(t *testing.T) {
		st, isQuery, ok := parseOSC7501("?")
		if !ok || !isQuery || st != nil {
			t.Fatalf("got (%v, %v, %v), want (nil, true, true)", st, isQuery, ok)
		}
	})

	t.Run("valid blocked with base64 msg and title", func(t *testing.T) {
		msg := base64.StdEncoding.EncodeToString([]byte("Apply 3 to add, 1 to change?"))
		title := base64.RawStdEncoding.EncodeToString([]byte("Terraform Plan"))
		payload := fmt.Sprintf("state=blocked:kind=permission:app=terraform:id=root/plan:title=%s:msg=%s:progress=42.6", title, msg)
		st, isQuery, ok := parseOSC7501(payload)
		if !ok || isQuery || st == nil {
			t.Fatalf("parse failed: (%v, %v, %v)", st, isQuery, ok)
		}
		if st.State != "blocked" || st.Kind != "permission" || st.App != "terraform" || st.ID != "root/plan" {
			t.Fatalf("unexpected status fields: %+v", st)
		}
		if st.Title != "Terraform Plan" || st.Msg != "Apply 3 to add, 1 to change?" {
			t.Fatalf("unexpected decoded text: title=%q msg=%q", st.Title, st.Msg)
		}
		if st.Progress == nil || *st.Progress != 43 {
			t.Fatalf("unexpected progress: %v", st.Progress)
		}
	})

	t.Run("clear state", func(t *testing.T) {
		st, isQuery, ok := parseOSC7501("state=clear")
		if !ok || isQuery || st != nil {
			t.Fatalf("clear should return (nil, false, true), got (%v, %v, %v)", st, isQuery, ok)
		}
	})

	t.Run("rejects invalid inputs", func(t *testing.T) {
		badCtrl := base64.StdEncoding.EncodeToString([]byte("ok\x00bad"))
		cases := []string{
			"",
			"app=claude", // missing state
			"state=unknown",
			"state=working:msg=!!!notbase64!!!",
			"state=working:msg=" + badCtrl,
			"state=working:app=" + strings.Repeat("a", osc7501MaxApp+1),
			"state=working:id=a/b/c/d/e/f/g/h/i", // 9 segments > 8
			"state=working:progress=101",
		}
		for _, tc := range cases {
			if st, _, ok := parseOSC7501(tc); ok {
				t.Errorf("expected rejection for %q, got %+v", tc, st)
			}
		}
	})
}

func TestParseOSC7577(t *testing.T) {
	now := time.Unix(1795543200, 0)
	token := generateOSC7577Token()
	if len(token) < 22 || len(token) > 64 {
		t.Fatalf("unexpected token length %d", len(token))
	}

	argv := strings.Join([]string{
		base64.StdEncoding.EncodeToString([]byte("claude")),
		base64.StdEncoding.EncodeToString([]byte("--resume")),
		base64.StdEncoding.EncodeToString([]byte("sess-123")),
	}, ",")
	cwd := base64.StdEncoding.EncodeToString([]byte("/Users/demo/project"))
	body := fmt.Sprintf("pid=4242:time=%d:argv=%s:cwd=%s", now.Unix(), argv, cwd)
	payload := signOSC7577(body, token)

	res, ok := parseOSC7577(payload, token, now.Add(15*time.Second))
	if !ok || res == nil {
		t.Fatalf("expected valid resume record, got (%v, %v)", res, ok)
	}
	if res.PID != 4242 || res.CWD != "/Users/demo/project" || len(res.Argv) != 3 || res.Argv[0] != "claude" || res.Argv[2] != "sess-123" {
		t.Fatalf("unexpected resume record: %+v", res)
	}

	// Clear record
	clearPayload := signOSC7577(fmt.Sprintf("pid=4242:time=%d:clear=1", now.Unix()), token)
	res, ok = parseOSC7577(clearPayload, token, now)
	if !ok || res != nil {
		t.Fatalf("expected clear to return (nil, true), got (%v, %v)", res, ok)
	}

	// Reject wrong token
	if _, ok := parseOSC7577(payload, "wrong-token", now); ok {
		t.Fatal("expected wrong token to be rejected")
	}
	// Reject empty token
	if _, ok := parseOSC7577(payload, "", now); ok {
		t.Fatal("expected empty token to be rejected")
	}
	// Reject tampered payload
	if _, ok := parseOSC7577(strings.Replace(payload, "pid=4242", "pid=9999", 1), token, now); ok {
		t.Fatal("expected tampered payload to be rejected")
	}
	// Reject stale timestamp (> 60s)
	if _, ok := parseOSC7577(payload, token, now.Add(61*time.Second)); ok {
		t.Fatal("expected stale timestamp to be rejected")
	}
}
