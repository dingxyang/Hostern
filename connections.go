package main

import (
	"github.com/dingxyang/localterm/internal/i18n"
	"github.com/dingxyang/localterm/internal/store"
)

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

func localProxyEnv(e store.Entry) []string {
	var env []string
	if e.ProxyURL != "" {
		for _, name := range []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
			env = append(env, name+"="+e.ProxyURL)
		}
	}
	if e.NoProxy != "" {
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
