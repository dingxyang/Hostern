package sshconfig

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseFileWithRecursiveIncludeAndCycleGuard(t *testing.T) {
	dir := t.TempDir()
	confD := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confD, 0o700); err != nil {
		t.Fatal(err)
	}
	mainCfg := filepath.Join(dir, "config")
	subA := filepath.Join(confD, "a.conf")
	subB := filepath.Join(confD, "b.conf")

	if err := os.WriteFile(mainCfg, []byte(`
# Top comment
Include conf.d/*.conf

Host * !excluded
  ServerAliveInterval 30

Host prod web-1
  HostName 10.0.0.10
  User deploy
  Port 2222
  IdentityFile ~/.ssh/id_prod
  ProxyJump bastion
  ServerAliveInterval 60
  LocalForward 8080 127.0.0.1:80
  RemoteForward 9000 localhost:3000
  DynamicForward 1080
`), 0o600); err != nil {
		t.Fatal(err)
	}
	// subA includes subB, and subB cycles back to mainCfg.
	if err := os.WriteFile(subA, []byte(`
Include b.conf
Host staging
  HostName staging.example.com
  User ops
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subB, []byte(`
Include `+mainCfg+`
Host db
  HostName 10.0.0.20
  Port=5432
`), 0o600); err != nil {
		t.Fatal(err)
	}

	hosts, err := ParseFile(mainCfg)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}
	if len(hosts) != 4 {
		t.Fatalf("got %d hosts (%+v), want 4 (db, staging, prod, web-1)", len(hosts), hosts)
	}
	byAlias := make(map[string]HostConfig, len(hosts))
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}
	prod, ok := byAlias["prod"]
	if !ok {
		t.Fatal("missing prod host")
	}
	if prod.HostName != "10.0.0.10" || prod.User != "deploy" || prod.Port != "2222" ||
		prod.IdentityFile != "~/.ssh/id_prod" || prod.ProxyJump != "bastion" || prod.ServerAliveInterval != 60 {
		t.Fatalf("unexpected prod config: %+v", prod)
	}
	if !slices.Equal(prod.LocalForwards, []string{"8080:127.0.0.1:80"}) ||
		!slices.Equal(prod.RemoteForwards, []string{"9000:localhost:3000"}) ||
		!slices.Equal(prod.DynamicForwards, []string{"1080"}) {
		t.Fatalf("unexpected forwards: %+v", prod)
	}
	if db := byAlias["db"]; db.Port != "5432" || db.HostName != "10.0.0.20" {
		t.Fatalf("unexpected db config: %+v", db)
	}
	if _, hasWildcard := byAlias["*"]; hasWildcard {
		t.Fatal("wildcard Host * should not be imported")
	}
}

func TestBuildSSHAndSFTPMasterArgs(t *testing.T) {
	spec := ConnSpec{
		Host:                "prod",
		User:                "deploy",
		Port:                "2222",
		IdentityFile:        "~/.ssh/id_prod",
		ProxyJump:           "bastion",
		ServerAliveInterval: 60,
		PortForwards:        []string{"-L 8080:127.0.0.1:80", "-D 1080"},
		ExtraArgs:           `-o "StrictHostKeyChecking=no" -v`,
	}

	sshArgs, err := BuildSSHArgs(spec, "uptime")
	if err != nil {
		t.Fatalf("BuildSSHArgs failed: %v", err)
	}
	wantSSH := []string{
		"/usr/bin/ssh", "-tt",
		"-l", "deploy",
		"-p", "2222",
		"-i", "~/.ssh/id_prod",
		"-J", "bastion",
		"-o", "ServerAliveInterval=60",
		"-L", "8080:127.0.0.1:80",
		"-D", "1080",
		"-o", "StrictHostKeyChecking=no",
		"-v",
		"--", "prod",
		"uptime",
	}
	if !slices.Equal(sshArgs, wantSSH) {
		t.Fatalf("BuildSSHArgs =\n%q\nwant:\n%q", sshArgs, wantSSH)
	}

	sftpArgs, err := BuildSFTPMasterArgs(spec, "/tmp/test.sock")
	if err != nil {
		t.Fatalf("BuildSFTPMasterArgs failed: %v", err)
	}
	if !slices.Contains(sftpArgs, "ClearAllForwardings=yes") {
		t.Fatalf("SFTP master args missing ClearAllForwardings=yes: %q", sftpArgs)
	}
	if slices.Contains(sftpArgs, "-L") || slices.Contains(sftpArgs, "-D") {
		t.Fatalf("SFTP master args must omit port forwards: %q", sftpArgs)
	}
	if !slices.Contains(sftpArgs, "-J") || !slices.Contains(sftpArgs, "ServerAliveInterval=60") {
		t.Fatalf("SFTP master args should preserve ProxyJump and ServerAliveInterval: %q", sftpArgs)
	}
}

func TestParseExtraArgsErrorsAndPortForwards(t *testing.T) {
	if _, err := ParseExtraArgs(`-o "unterminated`); err == nil {
		t.Fatal("expected error for unterminated quote")
	}
	if _, _, ok := ParsePortForward("-L bad"); ok {
		t.Fatal("expected invalid port forward")
	}
	if flag, val, ok := ParsePortForward("-R 9000:localhost:3000"); !ok || flag != "-R" || val != "9000:localhost:3000" {
		t.Fatalf("unexpected ParsePortForward: %q %q %v", flag, val, ok)
	}
}
