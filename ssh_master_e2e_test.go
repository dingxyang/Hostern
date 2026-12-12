//go:build e2e && !windows

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Use the system OpenSSH client and a local SSH server. The authenticated
// transport must outlive its first terminal and carry the SFTP subsystem.
func TestSharedSSHTransport(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH unavailable")
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "hostern-test")
	if err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(identity, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(key.Marshal(), allowed.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("unexpected public key")
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var logins atomic.Int32
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				conn, channels, requests, err := ssh.NewServerConn(raw, config)
				if err != nil {
					raw.Close()
					return
				}
				defer conn.Close()
				logins.Add(1)
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					ch, requests, err := incoming.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range requests {
							switch req.Type {
							case "pty-req":
								_ = req.Reply(true, nil)
							case "exec":
								_ = req.Reply(true, nil)
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
								return
							case "subsystem":
								_ = req.Reply(true, nil)
								srv, err := sftp.NewServer(ch)
								if err == nil {
									_ = srv.Serve()
									_ = srv.Close()
								}
								return
							default:
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}()
		}
	}()
	app := &localTerm{}
	host := store.Entry{ID: "one", Kind: store.Host, Host: "127.0.0.1", User: "test", IdentityFile: identity, Port: strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), ExtraSSHArgs: "-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityAgent=none", StartupCommand: "true"}
	first, releaseFirst, err := app.acquireMaster(host)
	if err != nil {
		t.Fatal(err)
	}
	second, releaseSecond, err := app.acquireMaster(host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.masterCleanup.Wait() })
	t.Cleanup(releaseFirst)
	t.Cleanup(releaseSecond)
	if first != second {
		t.Fatal("leases use different transports")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for range 2 {
		args := first.command(host)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		// A persistent master inherits stdio; give it regular files.

		log, err := os.CreateTemp(t.TempDir(), "ssh")
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = log
		err = cmd.Run()
		log.Close()
		if err != nil {
			data, _ := os.ReadFile(log.Name())
			t.Fatalf("ssh session: %v %s", err, data)
		}
	}
	releaseFirst()
	client, err := dialFiles(ctx, second.socket, host.Host, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Getwd(); err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	if logins.Load() != 1 {
		t.Fatalf("%d SSH authentications for two shells and SFTP", logins.Load())
	}
	releaseSecond()
	app.masterCleanup.Wait()
	if _, err := os.Stat(filepath.Dir(second.socket)); !os.IsNotExist(err) {
		t.Fatalf("last lease did not clean up its directory: %v", err)
	}
}
