package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/i18n"
	"github.com/dingxyang/localterm/internal/sshconfig"
	"github.com/dingxyang/localterm/internal/store"
)

func (e *editor) pageConfigured(id connectionPage) bool {
	if e == nil {
		return false
	}
	switch id {
	case connectionStartup:
		return strings.TrimSpace(e.entry.StartupCommand) != ""
	case connectionAppearance:
		return strings.TrimSpace(e.entry.ProjectTitle) != "" ||
			strings.TrimSpace(e.entry.ProjectIcon) != "" ||
			strings.TrimSpace(e.entry.ProjectImage) != ""
	case connectionTunnels:
		return strings.TrimSpace(e.entry.PortForwards) != ""
	case connectionProxy:
		if e.entry.Kind == store.Local {
			return e.entry.ProxyDisabled || strings.TrimSpace(e.entry.ProxyURL) != "" || strings.TrimSpace(e.entry.NoProxy) != ""
		}
		return strings.TrimSpace(e.entry.ProxyJump) != ""
	default:
		return false
	}
}

func (a *localTerm) testSSHConnection(form *editor) {
	if form == nil || form.testingConn || form.entry.Kind != store.Host {
		return
	}
	draft := form.entry
	trimmed := strings.TrimSpace(form.keepAliveInput)
	if trimmed == "" {
		draft.ServerAliveInterval = 0
	} else {
		sec, parseErr := strconv.Atoi(trimmed)
		if parseErr != nil || sec < 0 || sec > 86400 {
			form.page = connectionGeneral
			form.error = a.formatError(&store.ValidationError{Code: store.ErrSSHKeepAliveInvalid, Field: "serverAliveInterval"})
			return
		}
		draft.ServerAliveInterval = sec
	}
	validated, err := draft.Validated()
	if err != nil {
		var ve *store.ValidationError
		if errors.As(err, &ve) {
			form.showField(ve.Field)
		}
		form.error = a.formatError(err)
		return
	}
	form.error = ""
	form.testingConn = true
	form.testResult = ""
	form.testSuccess = false
	form.testSeq++
	seq := form.testSeq

	connArgs := validated.SSHConnectionArgs()
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=6",
	}
	args = append(args, connArgs...)
	args = append(args, "exit")

	a.runTask(func() func() {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, sshconfig.SSHBinary(), args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		elapsedMS := max(1, time.Since(start).Milliseconds())
		errOutput := strings.TrimSpace(stderr.String())
		if idx := strings.IndexByte(errOutput, '\n'); idx >= 0 {
			// Keep the last meaningful line from ssh stderr.
			lines := strings.Split(errOutput, "\n")
			errOutput = strings.TrimSpace(lines[len(lines)-1])
		}
		return func() {
			if form.testSeq != seq || !form.open {
				return
			}
			form.testingConn = false
			if runErr == nil {
				form.testSuccess = true
				form.testResult = fmt.Sprintf(a.tr("✓ 连接并认证成功（%d ms）", "✓ Connected & authenticated (%d ms)"), elapsedMS)
				return
			}
			lower := strings.ToLower(errOutput)
			if strings.Contains(lower, "permission denied") {
				form.testSuccess = true
				form.testResult = fmt.Sprintf(a.tr("✓ 主机可达（%d ms，连接时需在终端输入密码或私钥口令）", "✓ Host reachable (%d ms, password or passphrase required in terminal)"), elapsedMS)
				return
			}
			form.testSuccess = false
			if ctx.Err() == context.DeadlineExceeded {
				form.testResult = a.tr("连接超时（8 秒未响应）", "Connection timed out (8s)")
				return
			}
			if errOutput == "" {
				errOutput = runErr.Error()
			}
			form.testResult = a.tr("连接失败：", "Connection failed: ") + errOutput
		}
	})
}

func (e *editor) showField(field string) {
	switch field {
	case "startupCommand":
		e.page = connectionStartup
	case "projectTitle", "projectIcon", "projectImage":
		if e.entry.IsProject() {
			e.page = connectionAppearance
		}
	case "portForwards":
		e.page = connectionTunnels
	case "proxyJump", "proxyUrl", "noProxy":
		e.page = connectionProxy
	default:
		e.page = connectionGeneral
	}
}

func resolveProxy(e store.Entry, p store.Preferences, forceOn bool) store.Entry {
	if forceOn {
		e.ProxyDisabled = false
	}
	if e.ProxyURL == "" && (p.ProxyEnabled || forceOn) {
		e.ProxyURL = p.ProxyURL
		if e.NoProxy == "" {
			e.NoProxy = p.NoProxy
		}
	} else if e.ProxyURL == "" && p.ProxyURL != "" {
		e.ProxyDisabled = true
	}
	return e
}

var proxyNames = []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"}

func localProxyEnv(e store.Entry) []string {
	var env []string
	if e.ProxyDisabled {
		e.ProxyURL, e.NoProxy = "", ""
	}
	if e.ProxyURL != "" || e.ProxyDisabled {
		for _, name := range proxyNames {
			env = append(env, name+"="+e.ProxyURL)
		}
	}
	if e.NoProxy != "" || e.ProxyDisabled {
		env = append(env, "no_proxy="+e.NoProxy, "NO_PROXY="+e.NoProxy)
	}
	return env
}

func (a *localTerm) kindLabel(k store.EntryKind) string {
	switch k {
	case store.Category:
		return a.tr("分组", "Group")
	case store.Host:
		return a.tr("远程主机", "SSH host")
	default:
		return a.tr("本地工作目录", "Local directory")
	}
}

type connectionDrag string

func (a *localTerm) formatError(err error) string { return i18n.FormatError(err, a.tr) }
