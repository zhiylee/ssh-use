package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zhiylee/ssh-use/internal/client"
	"github.com/zhiylee/ssh-use/internal/config"
	"github.com/zhiylee/ssh-use/internal/gateway"
	"github.com/zhiylee/ssh-use/internal/model"
	"github.com/zhiylee/ssh-use/internal/paths"
	"github.com/zhiylee/ssh-use/internal/protocol"
)

func TestGatewayTransportParity(t *testing.T) {
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) {
			f := newGatewayFixtureOn(t, network)
			conn, enc, dec := gatewayConnect(t, f.agent)
			request := protocol.Message{Type: "exec", Host: "h", Command: "uptime", RequestID: "transport-parity"}
			if err := enc.Encode(request); err != nil {
				t.Fatal(err)
			}
			var id string
			for {
				var msg protocol.Message
				if err := dec.Decode(&msg); err != nil {
					t.Fatal(err)
				}
				if msg.ID != "" {
					id = msg.ID
				}
				if msg.Type == "final" {
					break
				}
			}
			conn.Close()
			duplicate := gatewayRequest(t, f.agent, request)
			if duplicate.ID != id || f.executor.calls.Load() != 1 {
				t.Fatalf("dedup: %v calls %d", duplicate, f.executor.calls.Load())
			}
			if reply := gatewayRequest(t, f.agent, protocol.Message{Type: "approval.decide", ID: id, Decision: "approve"}); reply.OK {
				t.Fatal("agent acquired admin authority")
			}
			own := gatewayRequest(t, f.agent, protocol.Message{Type: "jobs.list"})
			if !own.OK || len(own.Commands) != 1 || own.Commands[0].Source != "device:agent" {
				t.Fatal(own)
			}
			if snapshot := gatewayRequest(t, f.admin, protocol.Message{Type: "snapshot"}); !snapshot.OK || len(snapshot.Commands) != 1 {
				t.Fatal(snapshot)
			}
		})
	}
}
func TestManagedLocalServerUsesSharedGateway(t *testing.T) {
	runtimeDir, err := os.MkdirTemp("", "su-local-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(runtimeDir)
	t.Setenv("SSH_USE_RUNTIME_DIR", runtimeDir)
	t.Setenv("SSH_USE_DATA_DIR", t.TempDir())
	t.Setenv("SSH_USE_CONFIG_PATH", filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("SSH_USE_SERVERS_CONFIG", filepath.Join(t.TempDir(), "servers.yaml"))
	for _, env := range []string{"SSH_USE_CLIENT_CONFIG", "SSH_USE_SERVER", "SSH_USE_CA_FILE", "SSH_USE_TOKEN_FILE"} {
		t.Setenv(env, "")
	}
	cfg := config.Default()
	cfg.Hosts["h"] = config.Host{Addr: "127.0.0.1"}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- RunLocal(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("local server failed to stop")
		}
	})
	ready := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		c, err := net.DialTimeout("unix", paths.SocketPath(), 50*time.Millisecond)
		if err == nil {
			c.Close()
			ready = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		t.Fatal("local socket did not open")
	}
	manager, err := client.Load("agent")
	if err != nil {
		t.Fatal(err)
	}
	backend := manager.Servers[0]
	callCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if hosts, err := backend.Request(callCtx, protocol.Message{Type: "hosts.list"}); err != nil || len(hosts.Hosts) != 1 {
		t.Fatalf("local gRPC: %v %v", hosts, err)
	}
	conn, err := backend.Connect(callCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := conn.Send(protocol.Message{Type: "exec", Host: "h", Command: "rm -rf /", RequestID: "local-blocked"}); err != nil {
		t.Fatal(err)
	}
	for {
		msg, err := conn.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if msg.Type == "final" {
			if msg.SSHUseErrorCode != "policy_blocked" {
				t.Fatal(msg)
			}
			break
		}
	}
	jobs, err := backend.Request(callCtx, protocol.Message{Type: "jobs.list"})
	if err != nil || len(jobs.Commands) != 1 {
		t.Fatalf("%v %v", jobs, err)
	}
	// Every role uses the same protocol and the server validates its authority.
	if reply, err := backend.Request(callCtx, protocol.Message{Type: "daemon.pause", Paused: true}); err == nil || reply.SSHUseErrorCode != "forbidden" {
		t.Fatalf("local role leaked: %v %v", reply, err)
	}
	admin, err := gateway.LoadClient(filepath.Join(paths.LocalServerDir(), "admin", "client.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := gateway.Request(callCtx, admin, protocol.Message{Type: "snapshot"}); err != nil || !reply.OK {
		t.Fatalf("%v %v", reply, err)
	}
}

func TestGatewayJobListingIsIdentityScoped(t *testing.T) {
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) {
			f := newGatewayFixtureOn(t, network)
			for id, owner := range map[string]string{"mine": "agent", "other": "another-device"} {
				f.s.addCommand(&commandState{record: model.CommandRecord{ID: id, Source: "device:" + owner, Status: model.StatusDone}})
			}
			own := gatewayRequest(t, f.agent, protocol.Message{Type: "jobs.list"})
			if !own.OK || len(own.Commands) != 1 || own.Commands[0].ID != "mine" {
				t.Fatal("job listing leaked another identity", own)
			}
			all := gatewayRequest(t, f.admin, protocol.Message{Type: "jobs.list"})
			if !all.OK || len(all.Commands) != 2 {
				t.Fatal(all)
			}
		})
	}
}
