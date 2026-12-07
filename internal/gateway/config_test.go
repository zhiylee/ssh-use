package gateway

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zhiylee/ssh-use/internal/paths"
)

func TestInitPortableConfigAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "server")
	if err := Init(dir, "example.test", "7443"); err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, "example.test", "7443"); err == nil {
		t.Fatal("overwrote credentials")
	}
	for _, name := range []string{"tls.key", "auth.yaml", "admin/token", "agent/token"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("%s permissions: %v %v", name, info, err)
		}
	}
	cfg, err := LoadClient(filepath.Join(dir, "agent", "client.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Endpoint != "example.test:7443" || cfg.TokenFile != filepath.Join(dir, "agent", "token") {
		t.Fatalf("config: %#v", cfg)
	}
	auth, err := LoadAuth(filepath.Join(dir, "auth.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(cfg.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	name, role := auth.Authenticate(string(token[:len(token)-1]))
	if name != "agent" || role != "agent" {
		t.Fatalf("auth: %s %s", name, role)
	}
}

func TestInvalidExplicitClientNeverSelectsLocal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "client.yaml")
	if _, err := LoadClient(file); err == nil {
		t.Fatal("missing explicit configuration accepted")
	}
	for _, data := range []string{"{}\n", "endpoint: localhost:7443\n", "endpoint: https://localhost:7443\ntoken_file: token\n", "endpoint: localhost:7443\ntoken_file: token\nunknown: true\n"} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadClient(file); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
}

func TestIssueAndRevokeDeviceCredentials(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "server")
	if err := Init(dir, "127.0.0.1", "7443"); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "device")
	if err := EditClient(dir, "laptop", "admin", out, "127.0.0.1:7443", false); err != nil {
		t.Fatal(err)
	}
	auth, err := LoadAuth(filepath.Join(dir, "auth.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if auth.Clients["laptop"].Role != "admin" {
		t.Fatal("device not persisted")
	}
	if err := EditClient(dir, "laptop", "agent", out, "127.0.0.1:7443", false); err == nil {
		t.Fatal("duplicate identity accepted")
	}
	if err := EditClient(dir, "admin", "", "", "", true); err != nil {
		t.Fatal(err)
	}
	if err := EditClient(dir, "laptop", "", "", "", true); err == nil {
		t.Fatal("last admin removed")
	}
	if err := EditClient(dir, "agent", "", "", "", true); err != nil {
		t.Fatal(err)
	}
	auth, err = LoadAuth(filepath.Join(dir, "auth.yaml"))
	if err != nil || len(auth.Clients) != 1 {
		t.Fatalf("revoke: %#v %v", auth, err)
	}
}

func TestManagedCredentialsInitializeAtomically(t *testing.T) {
	t.Setenv("SSH_USE_DATA_DIR", t.TempDir())
	t.Setenv("SSH_USE_RUNTIME_DIR", t.TempDir())
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- EnsureLocal() }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(paths.LocalServerDir(), "agent", "token")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureLocal(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(file)
	if !bytes.Equal(before, after) {
		t.Fatal("existing credentials were rotated")
	}
	cfg, err := LoadClient(filepath.Join(paths.LocalServerDir(), "agent", "client.yaml"))
	if err != nil || cfg.Endpoint != "unix://"+paths.SocketPath() {
		t.Fatalf("%v %v", cfg, err)
	}
}
