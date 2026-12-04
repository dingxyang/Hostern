package sshconfig

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// HostConfig represents a concrete (non-wildcard) Host block parsed from ~/.ssh/config.
type HostConfig struct {
	Alias               string
	HostName            string
	User                string
	Port                string
	IdentityFile        string
	ProxyJump           string
	ServerAliveInterval int
	LocalForwards       []string
	RemoteForwards      []string
	DynamicForwards     []string
}

// ParseDefault parses ~/.ssh/config for the current user.
func ParseDefault() ([]HostConfig, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return ParseFile(filepath.Join(home, ".ssh", "config"))
}

// ParseFile parses an OpenSSH config file and recursively resolves Include directives
// with cycle protection.
func ParseFile(path string) ([]HostConfig, error) {
	home, _ := os.UserHomeDir()
	absPath, err := filepath.Abs(expandHome(path, home))
	if err != nil {
		absPath = path
	}
	p := &parser{
		home:    home,
		sshDir:  filepath.Dir(absPath),
		visited: make(map[string]bool),
		hosts:   make(map[string]*HostConfig),
	}
	if err := p.parseFile(absPath); err != nil {
		return nil, err
	}
	out := make([]HostConfig, 0, len(p.order))
	for _, alias := range p.order {
		if cfg, ok := p.hosts[alias]; ok {
			out = append(out, *cfg)
		}
	}
	return out, nil
}

type parser struct {
	home    string
	sshDir  string
	visited map[string]bool
	hosts   map[string]*HostConfig
	order   []string
}

func (p *parser) parseFile(path string) error {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	if p.visited[clean] {
		return nil
	}
	p.visited[clean] = true

	f, err := os.Open(clean)
	if err != nil {
		return err
	}
	defer f.Close()

	var current []*HostConfig
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := stripComment(sc.Text())
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val := splitDirective(line)
		if key == "" {
			continue
		}
		lowerKey := strings.ToLower(key)
		switch lowerKey {
		case "include":
			for _, pattern := range splitFields(val) {
				p.includePattern(filepath.Dir(clean), pattern)
			}
		case "match":
			// Stop applying directives to previous Host block when entering a Match block.
			current = nil
		case "host":
			current = nil
			for _, pat := range splitFields(val) {
				if isConcreteAlias(pat) {
					cfg, exists := p.hosts[pat]
					if !exists {
						cfg = &HostConfig{Alias: pat}
						p.hosts[pat] = cfg
						p.order = append(p.order, pat)
					}
					current = append(current, cfg)
				}
			}
		default:
			if len(current) == 0 {
				continue
			}
			v := unquote(val)
			for _, cfg := range current {
				applyDirective(cfg, lowerKey, v)
			}
		}
	}
	return sc.Err()
}

func (p *parser) includePattern(baseDir, pattern string) {
	pattern = expandHome(unquote(pattern), p.home)
	if !filepath.IsAbs(pattern) {
		// OpenSSH resolves relative Include paths against ~/.ssh (or the config's dir).
		candidate := filepath.Join(p.sshDir, pattern)
		matches, _ := filepath.Glob(candidate)
		if len(matches) == 0 && baseDir != p.sshDir {
			candidate = filepath.Join(baseDir, pattern)
			matches, _ = filepath.Glob(candidate)
		}
		sort.Strings(matches)
		for _, m := range matches {
			_ = p.parseFile(m)
		}
		return
	}
	matches, _ := filepath.Glob(pattern)
	sort.Strings(matches)
	for _, m := range matches {
		_ = p.parseFile(m)
	}
}

func applyDirective(cfg *HostConfig, key, val string) {
	switch key {
	case "hostname":
		if cfg.HostName == "" {
			cfg.HostName = val
		}
	case "user":
		if cfg.User == "" {
			cfg.User = val
		}
	case "port":
		if cfg.Port == "" {
			cfg.Port = val
		}
	case "identityfile":
		if cfg.IdentityFile == "" {
			cfg.IdentityFile = val
		}
	case "proxyjump":
		if cfg.ProxyJump == "" {
			cfg.ProxyJump = val
		}
	case "serveraliveinterval":
		if cfg.ServerAliveInterval == 0 {
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				cfg.ServerAliveInterval = n
			}
		}
	case "localforward":
		if f := formatForwardArg(val); f != "" {
			cfg.LocalForwards = append(cfg.LocalForwards, f)
		}
	case "remoteforward":
		if f := formatForwardArg(val); f != "" {
			cfg.RemoteForwards = append(cfg.RemoteForwards, f)
		}
	case "dynamicforward":
		if val != "" {
			cfg.DynamicForwards = append(cfg.DynamicForwards, val)
		}
	}
}

func formatForwardArg(val string) string {
	fields := splitFields(val)
	if len(fields) == 2 {
		return fields[0] + ":" + fields[1]
	}
	return strings.TrimSpace(val)
}

func isConcreteAlias(pat string) bool {
	if pat == "" || strings.HasPrefix(pat, "!") {
		return false
	}
	return !strings.ContainsAny(pat, "*?")
}

func stripComment(line string) string {
	inQuote := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuote = !inQuote
		case '#':
			if !inQuote {
				return line[:i]
			}
		}
	}
	return line
}

func splitDirective(line string) (string, string) {
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' || line[i] == '\t' || line[i] == '=' {
			key := line[:i]
			rest := strings.TrimLeft(line[i:], " \t")
			if strings.HasPrefix(rest, "=") {
				rest = strings.TrimLeft(rest[1:], " \t")
			}
			return key, strings.TrimSpace(rest)
		}
	}
	return line, ""
}

func splitFields(s string) []string {
	var fields []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '"':
			inQuote = !inQuote
		case !inQuote && (ch == ' ' || ch == '\t'):
			if cur.Len() > 0 {
				fields = append(fields, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

func expandHome(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}
