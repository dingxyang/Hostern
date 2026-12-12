package sshconfig

import (
	"errors"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"unicode"
)

// ConnSpec holds the SSH connection parameters needed to construct ssh/sftp commands.
type ConnSpec struct {
	Host                string
	User                string
	Port                string
	IdentityFile        string
	ProxyJump           string
	ServerAliveInterval int
	PortForwards        []string
	ExtraArgs           string
}

// ParseExtraArgs splits shell-like extra SSH arguments while honoring single/double quotes and backslash escapes.
func ParseExtraArgs(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) {
		return nil, errors.New("extra SSH arguments must be single-line")
	}
	var args []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	hasToken := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			hasToken = true
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasToken = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasToken = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t') {
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteByte(ch)
		hasToken = true
	}
	if escaped || inSingle || inDouble {
		return nil, errors.New("unterminated quote or escape in extra SSH arguments")
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args, nil
}

// SplitPortForwards splits a newline- or comma-separated list of port forward specs.
func SplitPortForwards(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		for _, part := range strings.Split(line, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// ParsePortForward parses a single port forward spec into its SSH flag ("-L", "-R", "-D") and value.
// Accepted forms:
//   - "-L 8080:localhost:80", "-L8080:localhost:80", "L 8080:localhost:80"
//   - "-R 9000:localhost:3000"
//   - "-D 1080", "-D 127.0.0.1:1080"
func ParsePortForward(spec string) (flag string, value string, ok bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.ContainsFunc(spec, unicode.IsControl) {
		return "", "", false
	}
	spec = strings.TrimPrefix(spec, "-")
	if len(spec) < 2 {
		return "", "", false
	}
	switch spec[0] {
	case 'L', 'R', 'D':
		flag = "-" + string(spec[0])
		value = strings.TrimSpace(spec[1:])
	default:
		return "", "", false
	}
	if value == "" || strings.ContainsAny(value, " \t") {
		return "", "", false
	}
	if flag == "-D" {
		// [bind_address:]port
		parts := strings.Split(value, ":")
		portStr := parts[len(parts)-1]
		if !validPort(portStr) {
			return "", "", false
		}
		return flag, value, true
	}
	// [bind_address:]port:host:hostport (at least 3 colon-separated components)
	parts := strings.Split(value, ":")
	if len(parts) < 3 {
		return "", "", false
	}
	if !validPort(parts[len(parts)-1]) {
		return "", "", false
	}
	return flag, value, true
}

func validPort(s string) bool {
	p, err := strconv.ParseUint(s, 10, 16)
	return err == nil && p > 0
}

// BuildConnectionArgs returns common SSH connection flags without port forwards.
func BuildConnectionArgs(spec ConnSpec, includeForwards bool) ([]string, error) {
	var args []string
	if spec.User != "" {
		args = append(args, "-l", spec.User)
	}
	if spec.Port != "" {
		args = append(args, "-p", spec.Port)
	}
	if spec.IdentityFile != "" {
		args = append(args, "-i", spec.IdentityFile)
	}
	if spec.ProxyJump != "" {
		args = append(args, "-J", spec.ProxyJump)
	}
	if spec.ServerAliveInterval > 0 {
		args = append(args, "-o", "ServerAliveInterval="+strconv.Itoa(spec.ServerAliveInterval))
	}
	if includeForwards {
		for _, raw := range spec.PortForwards {
			flag, val, ok := ParsePortForward(raw)
			if !ok {
				return nil, errors.New("invalid port forward: " + raw)
			}
			args = append(args, flag, val)
		}
		if spec.ExtraArgs != "" {
			extra, err := ParseExtraArgs(spec.ExtraArgs)
			if err != nil {
				return nil, err
			}
			args = append(args, extra...)
		}
	}
	return append(args, "--", spec.Host), nil
}

func SSHBinary() string {
	if path, err := exec.LookPath("ssh"); err == nil {
		return path
	}
	if runtime.GOOS == "windows" {
		return "ssh.exe"
	}
	return "/usr/bin/ssh"
}

// BuildSSHArgs builds the complete SSH command for interactive or startup-command terminals.
func BuildSSHArgs(spec ConnSpec, startupCmd string) ([]string, error) {
	connArgs, err := BuildConnectionArgs(spec, true)
	if err != nil {
		return nil, err
	}
	args := append([]string{SSHBinary(), "-tt"}, connArgs...)
	if startupCmd != "" {
		args = append(args, startupCmd)
	}
	return args, nil
}

// BuildSFTPMasterArgs builds the SSH ControlMaster command for SFTP sessions,
// preserving ClearAllForwardings=yes and omitting port forwards.
func BuildSFTPMasterArgs(spec ConnSpec, socket string) ([]string, error) {
	connArgs, err := BuildConnectionArgs(spec, false)
	if err != nil {
		return nil, err
	}
	args := []string{
		SSHBinary(), "-N", "-S", socket,
		"-o", "ControlMaster=auto", "-o", "ControlPersist=60",
		"-o", "ClearAllForwardings=yes",
		"-o", "ForkAfterAuthentication=no",
	}
	extra, err := ParseExtraArgs(spec.ExtraArgs)
	if err != nil {
		return nil, err
	}
	args = append(args, extra...)
	return append(args, connArgs...), nil
}
