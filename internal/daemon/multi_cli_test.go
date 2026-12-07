package daemon

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zhiylee/ssh-use/internal/client"
	"github.com/zhiylee/ssh-use/internal/config"
	"github.com/zhiylee/ssh-use/internal/gateway"
	"gopkg.in/yaml.v3"
)

func TestMultiServerCLIWorkflow(t *testing.T) {
	f := newGatewayFixture(t)
	dir, err := os.MkdirTemp("", "su-multi-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	binary := filepath.Join(dir, "ssh-use")
	build := exec.Command("go", "build", "-o", binary, "./cmd/ssh-use")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for role, cfg := range map[string]gateway.ClientConfig{"agent": f.agent, "admin": f.admin} {
		data, _ := yaml.Marshal(cfg)
		if err := os.WriteFile(filepath.Join(f.dir, role, "client.yaml"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	localConfig := filepath.Join(dir, "config.yaml")
	cfg := config.Default()
	cfg.Hosts["h"] = config.Host{Addr: "127.0.0.1"}
	cfg.Hosts["only-local"] = config.Host{Addr: "127.0.0.1"}
	data, _ := yaml.Marshal(cfg)
	if err := os.WriteFile(localConfig, data, 0600); err != nil {
		t.Fatal(err)
	}
	registryFile := filepath.Join(dir, "servers.yaml")
	registry := client.Registry{TUI: client.DefaultConsole(), Servers: map[string]client.ServerConfig{"local": {Local: true}, "office": {Agent: filepath.Join(f.dir, "agent", "client.yaml"), Admin: filepath.Join(f.dir, "admin", "client.yaml")}}}
	saveRegistry := func() {
		t.Helper()
		data, _ := yaml.Marshal(registry)
		if err := os.WriteFile(registryFile, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	saveRegistry()
	env := []string{}
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "SSH_USE_") {
			env = append(env, item)
		}
	}
	env = append(env, "SSH_USE_CONFIG_PATH="+localConfig, "SSH_USE_DATA_DIR="+filepath.Join(dir, "data"), "SSH_USE_RUNTIME_DIR="+dir, "SSH_USE_SERVERS_CONFIG="+registryFile)
	local := exec.Command(binary, "daemon")
	local.Env = env
	var log bytes.Buffer
	local.Stdout = &log
	local.Stderr = &log
	if err := local.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		local.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- local.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("local: %v %s", err, log.String())
			}
		case <-time.After(3 * time.Second):
			local.Process.Kill()
			<-done
			t.Error("local server did not stop")
		}
	})
	for deadline := time.Now().Add(3 * time.Second); ; {
		c, err := net.DialTimeout("unix", filepath.Join(dir, "ssh-use.sock"), 50*time.Millisecond)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("local server: %s", log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	run := func(args ...string) (string, string, int) {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Env = env
		var out, errOut bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errOut
		err := cmd.Run()
		code := 0
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				code = exit.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		return out.String(), errOut.String(), code
	}
	if out, errOut, code := run("hosts", "list", "--json"); code != 0 {
		t.Fatalf("%d %s %s", code, out, errOut)
	} else {
		var groups []client.Result
		if json.Unmarshal([]byte(out), &groups) != nil || len(groups) != 2 {
			t.Fatal(out)
		}
	}
	if _, errOut, code := run("exec", "h", "--", "rm -rf /"); code != 1 || !strings.Contains(errOut, "ambiguous") {
		t.Fatalf("%d %s", code, errOut)
	}
	for _, name := range []string{"local", "office"} {
		if _, errOut, code := run("exec", "--server", name, "--request-id", "same-request", "h", "--", "rm -rf /"); code != 126 || !strings.Contains(errOut, "policy_blocked") {
			t.Fatalf("%s: %d %s", name, code, errOut)
		}
	}
	out, errOut, code := run("jobs", "list")
	var groups []client.Result
	if code != 0 || json.Unmarshal([]byte(out), &groups) != nil || len(groups) != 2 || len(groups[0].Message.Commands) != 1 || len(groups[1].Message.Commands) != 1 {
		t.Fatalf("%d %s %s", code, out, errOut)
	}
	id := groups[0].Message.Commands[0].ID
	if groups[1].Message.Commands[0].ID != id {
		t.Fatal("fixture must exercise colliding server-local task IDs")
	}
	if _, errOut, code := run("jobs", "get", id); code != 1 || !strings.Contains(errOut, "ambiguous") {
		t.Fatalf("%d %s", code, errOut)
	}
	if _, errOut, code := run("jobs", "get", "--server", "office", id); code != 0 {
		t.Fatalf("%d %s", code, errOut)
	}
	broken := f.agent
	broken.Endpoint = "127.0.0.1:1"
	brokenFile := filepath.Join(dir, "broken.yaml")
	data, _ = yaml.Marshal(broken)
	if err := os.WriteFile(brokenFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	registry.Servers["offline"] = client.ServerConfig{Agent: brokenFile}
	saveRegistry()
	out, _, code = run("hosts", "list", "--json")
	groups = nil
	if code != 1 || json.Unmarshal([]byte(out), &groups) != nil || len(groups) != 3 {
		t.Fatalf("partial list: %d %s", code, out)
	}
	if _, errOut, code := run("exec", "only-local", "--", "rm -rf /"); code != 1 || !strings.Contains(errOut, "unavailable") {
		t.Fatalf("incomplete discovery guessed: %d %s", code, errOut)
	}
	if _, errOut, code := run("exec", "--server", "local", "--request-id", "same-request", "h", "--", "rm -rf /"); code != 126 {
		t.Fatalf("offline server interfered with explicit recovery: %d %s", code, errOut)
	}
}
