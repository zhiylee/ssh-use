package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhiylee/ssh-use/internal/config"
	"github.com/zhiylee/ssh-use/internal/gateway"
	"github.com/zhiylee/ssh-use/internal/model"
	"github.com/zhiylee/ssh-use/internal/paths"
	"github.com/zhiylee/ssh-use/internal/protocol"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("SSH_USE_CONFIG_PATH", filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("SSH_USE_SERVERS_CONFIG", filepath.Join(t.TempDir(), "servers.yaml"))
	t.Setenv("SSH_USE_DATA_DIR", t.TempDir())
	t.Setenv("SSH_USE_RUNTIME_DIR", t.TempDir())
	for _, env := range []string{"SSH_USE_CLIENT_CONFIG", "SSH_USE_SERVER", "SSH_USE_CA_FILE", "SSH_USE_TOKEN_FILE"} {
		t.Setenv(env, "")
	}
}
func TestRegistryDefaultAndAtomicEdits(t *testing.T) {
	isolate(t)
	m, err := Load("agent")
	if err != nil || len(m.Servers) != 1 || m.Servers[0].Name() != "local" {
		t.Fatalf("%v %v", m, err)
	}
	if err := Edit("office", &ServerConfig{Agent: "bundles/agent/client.yaml", Admin: "bundles/admin/client.yaml"}); err != nil {
		t.Fatal(err)
	}
	m, err = Load("admin")
	if err != nil || len(m.Servers) != 2 {
		t.Fatalf("%v %v", m, err)
	}
	c := m.Servers[1].(*Client)
	if c.role != "admin" || !filepath.IsAbs(c.spec.Admin) {
		t.Fatal(c)
	}
	if err := Edit("local", nil); err != nil {
		t.Fatal(err)
	}
	m, err = Load("agent")
	if err != nil || len(m.Servers) != 1 || m.Servers[0].Name() != "office" {
		t.Fatalf("local was implicitly restored: %v %v", m, err)
	}
	if err := Edit("office", nil); err == nil {
		t.Fatal("removed last server")
	}
}
func TestRegistryStrictAndRemovedOverrides(t *testing.T) {
	isolate(t)
	for _, data := range []string{"servers: {}\n", "servers: {bad/name: {local: true}}\n", "servers: {a: {local: true}, b: {local: true}}\n", "servers: {a: {endpoint: old:7443}}\n", "servers: {a: {local: true, agent: x}}\n"} {
		if err := os.WriteFile(paths.ServersPath(), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load("agent"); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
	os.Remove(paths.ServersPath())
	t.Setenv("SSH_USE_SERVER", "old:7443")
	if _, err := Load("agent"); err == nil || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("%v", err)
	}
}

type fakeServer struct {
	name  string
	hosts []string
	jobs  []string
	err   error
	wait  bool
}

func (s *fakeServer) Name() string     { return s.name }
func (s *fakeServer) Endpoint() string { return s.name + ":7443" }
func (s *fakeServer) Connect(context.Context) (protocol.Connection, error) {
	return nil, errors.New("not used")
}
func (s *fakeServer) Request(ctx context.Context, m protocol.Message) (protocol.Message, error) {
	if s.wait {
		<-ctx.Done()
		return protocol.Message{}, ctx.Err()
	}
	if s.err != nil {
		return protocol.Message{}, s.err
	}
	r := protocol.Message{OK: true, Hosts: map[string]config.Host{}}
	for _, h := range s.hosts {
		r.Hosts[h] = config.Host{Addr: h}
	}
	for _, id := range s.jobs {
		r.Commands = append(r.Commands, model.CommandRecord{ID: id})
	}
	return r, nil
}
func TestResolveNeverGuessesAcrossServers(t *testing.T) {
	a := &fakeServer{name: "local", hosts: []string{"dev", "prod"}, jobs: []string{"same"}}
	b := &fakeServer{name: "office", hosts: []string{"prod"}, jobs: []string{"same"}}
	m := &Manager{Servers: []Server{a, b}}
	if _, err := m.Resolve(context.Background(), "", "host", "prod"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatal(err)
	}
	if s, err := m.Resolve(context.Background(), "", "host", "dev"); err != nil || s.Name() != "local" {
		t.Fatalf("%v %v", s, err)
	}
	if _, err := m.Resolve(context.Background(), "", "job", "same"); err == nil {
		t.Fatal("colliding job ids were merged")
	}
	b.err = errors.New("offline")
	if _, err := m.Resolve(context.Background(), "", "host", "dev"); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatal(err)
	}
	if s, err := m.Resolve(context.Background(), "local", "host", "prod"); err != nil || s != a {
		t.Fatalf("%v %v", s, err)
	}
}
func TestQueryPreservesPartialFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	result := Query(ctx, []Server{&fakeServer{name: "fast", hosts: []string{"h"}}, &fakeServer{name: "offline", wait: true}}, protocol.Message{Type: "hosts.list"})
	if result[0].Error != "" || result[0].Message.Hosts["h"].Addr != "h" || result[1].Error == "" {
		t.Fatal(result)
	}
}
func TestMissingRoleNeverUsesAnotherCredential(t *testing.T) {
	c := &Client{name: "office", role: "admin", spec: ServerConfig{Agent: "agent.yaml"}}
	if _, err := c.prepare(context.Background()); err == nil || !strings.Contains(err.Error(), "no admin") {
		t.Fatal(err)
	}
}
func TestLocalStartupFailureDoesNotFallback(t *testing.T) {
	isolate(t)
	old := startDaemonFn
	t.Cleanup(func() { startDaemonFn = old })
	startDaemonFn = func() error { return errors.New("cannot start") }
	c := &Client{name: "local", role: "agent", spec: ServerConfig{Local: true}}
	if _, err := c.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "cannot start") {
		t.Fatal(err)
	}
	if _, err := gateway.LoadClient(filepath.Join(paths.LocalServerDir(), "agent", "client.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestRoleBundlesCannotAddressDifferentServers(t *testing.T) {
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent.yaml")
	admin := filepath.Join(dir, "admin.yaml")
	if err := os.WriteFile(agent, []byte("endpoint: office:7443\ntoken_file: token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(admin, []byte("endpoint: cloud:7443\ntoken_file: token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c := &Client{name: "office", role: "agent", spec: ServerConfig{Agent: agent, Admin: admin}}
	if _, err := c.prepare(context.Background()); err == nil || !strings.Contains(err.Error(), "different endpoints") {
		t.Fatal(err)
	}
	c = &Client{name: "office", role: "agent", spec: ServerConfig{Admin: admin}}
	if c.Endpoint() != "cloud:7443" {
		t.Fatal("missing role hid configured endpoint")
	}
}
