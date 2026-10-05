package remote

import (
	"os"
	"path/filepath"
	"testing"
)

func tuiConfigFixture(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	for _, env := range []string{"SSH_USE_CONFIG_PATH", "SSH_USE_CLIENT_CONFIG", "SSH_USE_SERVER", "SSH_USE_CA_FILE", "SSH_USE_TOKEN_FILE"} {
		t.Setenv(env, "")
	}
	dir := filepath.Join(base, "ssh-use")
	if err := os.MkdirAll(filepath.Join(dir, "admin"), 0700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{
		"client.yaml":       "endpoint: gateway.test:10447\nca_file: agent/ca.pem\ntoken_file: agent/token\n",
		"admin/client.yaml": "endpoint: gateway.test:10447\nca_file: ca.pem\ntoken_file: token\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTUIAutomaticallySelectsAdminAndRestoresAgent(t *testing.T) {
	dir := tuiConfigFixture(t)
	before, err := LoadClient()
	if err != nil {
		t.Fatal(err)
	}
	restore, err := UseTUIClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	console, err := LoadClient()
	if err != nil {
		t.Fatal(err)
	}
	if console.Endpoint != before.Endpoint || console.TokenFile != filepath.Join(dir, "admin", "token") || console.CAFile != filepath.Join(dir, "admin", "ca.pem") {
		t.Fatalf("console configuration: %#v", console)
	}
	restore()
	after, err := LoadClient()
	if err != nil || after != before || after.TokenFile != filepath.Join(dir, "agent", "token") {
		t.Fatalf("default agent changed: %#v %v", after, err)
	}
}

func TestTUIHonorsExplicitRemoteConfiguration(t *testing.T) {
	for _, env := range []string{"SSH_USE_CLIENT_CONFIG", "SSH_USE_SERVER", "SSH_USE_CA_FILE", "SSH_USE_TOKEN_FILE"} {
		t.Run(env, func(t *testing.T) {
			tuiConfigFixture(t)
			t.Setenv(env, "explicit-selection")
			restore, err := UseTUIClientConfig()
			if err != nil {
				t.Fatal(err)
			}
			defer restore()
			if got := os.Getenv(env); got != "explicit-selection" {
				t.Fatalf("explicit selection changed: %s=%q", env, got)
			}
			if env != "SSH_USE_CLIENT_CONFIG" && os.Getenv("SSH_USE_CLIENT_CONFIG") != "" {
				t.Fatal("automatically selected admin despite explicit remote configuration")
			}
		})
	}
}

func TestTUIWithoutAdminKeepsDefaultOrLocalConfiguration(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(map[bool]string{false: "default-client", true: "local"}[local], func(t *testing.T) {
			dir := tuiConfigFixture(t)
			if err := os.Remove(filepath.Join(dir, "admin", "client.yaml")); err != nil {
				t.Fatal(err)
			}
			if local {
				if err := os.Remove(filepath.Join(dir, "client.yaml")); err != nil {
					t.Fatal(err)
				}
			}
			before, err := LoadClient()
			if err != nil {
				t.Fatal(err)
			}
			restore, err := UseTUIClientConfig()
			if err != nil {
				t.Fatal(err)
			}
			defer restore()
			after, err := LoadClient()
			if err != nil || after != before || os.Getenv("SSH_USE_CLIENT_CONFIG") != "" {
				t.Fatalf("fallback configuration changed: %#v %v", after, err)
			}
		})
	}
}

func TestTUIInvalidAdminDoesNotFallBackToDefault(t *testing.T) {
	dir := tuiConfigFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "admin", "client.yaml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	restore, err := UseTUIClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if _, err := LoadClient(); err == nil {
		t.Fatal("invalid admin configuration silently fell back to default")
	}
}

func TestTUIAdminUsesCustomConfigDirectory(t *testing.T) {
	dir := tuiConfigFixture(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("SSH_USE_CONFIG_PATH", filepath.Join(dir, "config.yaml"))
	restore, err := UseTUIClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	cfg, err := LoadClient()
	if err != nil || cfg.TokenFile != filepath.Join(dir, "admin", "token") {
		t.Fatalf("custom configuration directory: %#v %v", cfg, err)
	}
}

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
	t.Setenv("SSH_USE_CLIENT_CONFIG", filepath.Join(dir, "agent", "client.yaml"))
	for _, env := range []string{"SSH_USE_SERVER", "SSH_USE_CA_FILE", "SSH_USE_TOKEN_FILE"} {
		t.Setenv(env, "")
	}
	cfg, err := LoadClient()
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
	t.Setenv("SSH_USE_CLIENT_CONFIG", file)
	if _, err := LoadClient(); err == nil {
		t.Fatal("missing explicit configuration accepted")
	}
	for _, data := range []string{"{}\n", "endpoint: localhost:7443\n", "endpoint: https://localhost:7443\ntoken_file: token\n", "endpoint: localhost:7443\ntoken_file: token\nunknown: true\n"} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadClient(); err == nil {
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
