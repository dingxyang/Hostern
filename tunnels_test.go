package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func TestBuildTunnelDiagramSentencesAndNodes(t *testing.T) {
	app := &localTerm{}
	theme := ui.LightTheme()
	entry := store.Entry{Name: "Prod", Host: "prod.example.com"}

	// Local forward to remote loopback
	localRule, ok := parseTunnelRule("-L 8080:127.0.0.1:80")
	if !ok {
		t.Fatal("failed to parse -L rule")
	}
	specL := app.buildTunnelDiagram(theme, localRule, entry)
	if specL.Entry.Address != "127.0.0.1:8080" || specL.Relay.Address != "prod.example.com" || specL.Target.Address != "127.0.0.1:80" {
		t.Fatalf("unexpected -L nodes: %+v", specL)
	}
	if !strings.Contains(specL.Sentence, "本机 127.0.0.1:8080 进入") || !strings.Contains(specL.Sentence, "prod.example.com") || !strings.Contains(specL.Sentence, "远端主机本机服务 127.0.0.1:80") {
		t.Fatalf("unexpected -L sentence: %q", specL.Sentence)
	}

	// Local forward binding all interfaces to internal DB
	localLAN, ok := parseTunnelRule("-L 0.0.0.0:13306:10.0.0.5:3306")
	if !ok {
		t.Fatal("failed to parse -L LAN rule")
	}
	specLAN := app.buildTunnelDiagram(theme, localLAN, entry)
	if !strings.Contains(specLAN.Sentence, "允许局域网访问") || !strings.Contains(specLAN.Sentence, "远端可达目标 10.0.0.5:3306") {
		t.Fatalf("unexpected -L LAN sentence: %q", specLAN.Sentence)
	}

	// Remote forward to local service
	remoteRule, ok := parseTunnelRule("-R 9000:127.0.0.1:3000")
	if !ok {
		t.Fatal("failed to parse -R rule")
	}
	specR := app.buildTunnelDiagram(theme, remoteRule, entry)
	if specR.Entry.Address != "prod.example.com:9000" || specR.Target.Address != "127.0.0.1:3000" {
		t.Fatalf("unexpected -R nodes: %+v", specR)
	}
	if !strings.Contains(specR.Sentence, "远端 prod.example.com 的 9000 端口进入") || !strings.Contains(specR.Sentence, "本机服务 127.0.0.1:3000") {
		t.Fatalf("unexpected -R sentence: %q", specR.Sentence)
	}

	// Dynamic SOCKS5 forward
	dynRule, ok := parseTunnelRule("-D 1080")
	if !ok {
		t.Fatal("failed to parse -D rule")
	}
	specD := app.buildTunnelDiagram(theme, dynRule, entry)
	if specD.Entry.Address != "127.0.0.1:1080" || specD.Relay.Address != "prod.example.com" {
		t.Fatalf("unexpected -D nodes: %+v", specD)
	}
	if !strings.Contains(specD.Sentence, "本机 SOCKS5 代理 127.0.0.1:1080 进入") || !strings.Contains(specD.Sentence, "任意目标地址") {
		t.Fatalf("unexpected -D sentence: %q", specD.Sentence)
	}

	// English localization
	app.settings.prefs.Language = "en"
	specEn := app.buildTunnelDiagram(theme, remoteRule, entry)
	if !strings.Contains(specEn.Sentence, "Traffic enters at port 9000 on remote host prod.example.com") || !strings.Contains(specEn.Sentence, "local service 127.0.0.1:3000") {
		t.Fatalf("unexpected English -R sentence: %q", specEn.Sentence)
	}
}

func TestTunnelEditorAndManagerRenderLiveDiagramsPerRule(t *testing.T) {
	host := store.Entry{
		ID:           "web",
		Kind:         store.Host,
		Name:         "WebProd",
		Host:         "web.example.com",
		PortForwards: "-L 8080:127.0.0.1:80\n-R 9000:127.0.0.1:3000\n-D 1080",
	}
	app := &localTerm{
		tree:      newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json"), host),
		workspace: workspaceState{sidebar: 270},
		sshControlForward: func(_ context.Context, _, _, _, _, _ string) error {
			return nil
		},
	}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 1080, 760)

	// Open connection editor -> Tunnels page
	app.editEntry("web")
	view.Frame()
	click(t, view, "隧道配置")

	// Default builder preview shows example diagram
	if !view.HasText("示例示意") {
		t.Fatalf("expected builder example schematic tag; texts=%v", view.Texts())
	}
	// Every configured rule renders its own schematic & one-sentence explanation
	for _, want := range []string{
		"连接从本机 127.0.0.1:8080 进入，经 SSH 主机 web.example.com 加密转发，最终到达远端主机本机服务 127.0.0.1:80。",
		"连接从远端 web.example.com 的 9000 端口进入，经 SSH 反向隧道回传到本机，最终到达本机服务 127.0.0.1:3000。",
		"连接从本机 SOCKS5 代理 127.0.0.1:1080 进入，经 SSH 主机 web.example.com 加密代理，转发到远端可达的任意目标地址。",
	} {
		if !view.HasText(want) {
			t.Fatalf("expected rule sentence %q in editor; texts=%v", want, view.Texts())
		}
	}

	// Typing into builder inputs updates the real-time preview schematic immediately
	tabTo(t, view, "本机端口 / 地址")
	view.Type("15432")
	tabTo(t, view, "目标主机:端口")
	view.Type("10.0.0.9:5432")
	if !view.HasText("实时预览") || !view.HasText("连接从本机 127.0.0.1:15432 进入，经 SSH 主机 web.example.com 加密转发，最终到达远端可达目标 10.0.0.9:5432。") {
		t.Fatalf("builder live preview did not update in real time; texts=%v", view.Texts())
	}

	// Open live tunnel manager modal and verify per-rule diagrams render there too
	click(t, view, "取消")
	master, release, err := app.acquireMaster(host)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	tab := &session{
		master:        master,
		releaseMaster: func() {},
		entryID:       host.ID,
		name:          host.Name,
		kind:          store.Host,
		launchEntry:   host,
	}
	app.workspace.tabs = []*session{tab}
	app.activate(tab)
	app.openTunnelManager(tab)
	view.Frame()

	if !view.HasText("示例示意") || !view.HasText("连接从远端 web.example.com 的 9000 端口进入，经 SSH 反向隧道回传到本机，最终到达本机服务 127.0.0.1:3000。") {
		t.Fatalf("live tunnel manager missing per-rule schematic sentences; texts=%v", view.Texts())
	}
}
