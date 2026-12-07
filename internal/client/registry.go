package client

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zhiylee/ssh-use/internal/gateway"
	"github.com/zhiylee/ssh-use/internal/paths"
	"github.com/zhiylee/ssh-use/internal/protocol"
	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

// ConsoleConfig belongs to this client, never to an execution server.
type ConsoleConfig struct {
	Theme         string `yaml:"theme"`
	FocusPending  bool   `yaml:"focus_pending"`
	BellOnPending bool   `yaml:"bell_on_pending"`
}

func DefaultConsole() ConsoleConfig { return ConsoleConfig{Theme: "dark", FocusPending: true} }

type ServerConfig struct {
	Local bool   `yaml:"local,omitempty" json:"local,omitempty"`
	Agent string `yaml:"agent,omitempty" json:"agent,omitempty"`
	Admin string `yaml:"admin,omitempty" json:"admin,omitempty"`
}
type Registry struct {
	Servers map[string]ServerConfig `yaml:"servers"`
	TUI     ConsoleConfig           `yaml:"tui,omitempty"`
}
type Manager struct {
	Servers []Server
	TUI     ConsoleConfig
}

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func LoadRegistry() (*Registry, error) {
	r := &Registry{TUI: DefaultConsole()}
	if err := gateway.ReadYAML(paths.ServersPath(), r); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		r.Servers = map[string]ServerConfig{"local": {Local: true}}
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Registry) Validate() error {
	if len(r.Servers) == 0 {
		return fmt.Errorf("servers must contain at least one entry")
	}
	locals := 0
	for name, spec := range r.Servers {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("invalid server name %q", name)
		}
		if spec.Local {
			locals++
			if spec.Agent != "" || spec.Admin != "" {
				return fmt.Errorf("managed server %s cannot specify credential bundles", name)
			}
		} else if spec.Agent == "" && spec.Admin == "" {
			return fmt.Errorf("server %s requires agent or admin client bundle", name)
		}
	}
	if locals > 1 {
		return fmt.Errorf("only one managed local server is allowed")
	}
	if r.TUI.Theme != "dark" && r.TUI.Theme != "light" && r.TUI.Theme != "mono" {
		return fmt.Errorf("invalid tui.theme %q", r.TUI.Theme)
	}
	return nil
}
func Load(role string) (*Manager, error) {
	if role != "admin" && role != "agent" {
		return nil, fmt.Errorf("invalid client role %q", role)
	}
	for _, env := range []string{"SSH_USE_CLIENT_CONFIG", "SSH_USE_SERVER", "SSH_USE_CA_FILE", "SSH_USE_TOKEN_FILE"} {
		if os.Getenv(env) != "" {
			return nil, fmt.Errorf("%s was removed; register named servers with ssh-use servers add and use --server", env)
		}
	}
	if _, err := os.Stat(paths.ServersPath()); os.IsNotExist(err) {
		for _, old := range []string{"client.yaml", filepath.Join("admin", "client.yaml")} {
			if _, err := os.Stat(filepath.Join(filepath.Dir(paths.ConfigPath()), old)); err == nil {
				return nil, fmt.Errorf("implicit client.yaml selection was removed; register it with ssh-use servers add before connecting")
			}
		}
	}
	r, err := LoadRegistry()
	if err != nil {
		return nil, err
	}
	m := &Manager{TUI: r.TUI}
	names := make([]string, 0, len(r.Servers))
	for name := range r.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec := r.Servers[name]
		for _, p := range []*string{&spec.Agent, &spec.Admin} {
			*p = paths.ExpandHome(*p)
			if *p != "" && !filepath.IsAbs(*p) {
				*p = filepath.Join(filepath.Dir(paths.ServersPath()), *p)
			}
		}
		m.Servers = append(m.Servers, &Client{name: name, role: role, spec: spec})
	}
	return m, nil
}
func (m *Manager) Select(name string) ([]Server, error) {
	if name == "" {
		return m.Servers, nil
	}
	for _, s := range m.Servers {
		if s.Name() == name {
			return []Server{s}, nil
		}
	}
	return nil, fmt.Errorf("unknown server %q", name)
}

type Result struct {
	Server  string           `json:"server"`
	Message protocol.Message `json:"result"`
	Error   string           `json:"error,omitempty"`
}

// Query runs independent requests concurrently and always reports partial failure.
func Query(ctx context.Context, servers []Server, req protocol.Message) []Result {
	results := make([]Result, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		wg.Add(1)
		go func(i int, s Server) {
			defer wg.Done()
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			msg, err := s.Request(callCtx, req)
			results[i] = Result{Server: s.Name(), Message: msg}
			if err != nil {
				results[i].Error = err.Error()
			} else if !msg.OK {
				results[i].Error = msg.Error
				if results[i].Error == "" {
					results[i].Error = "request rejected"
				}
			}
		}(i, s)
	}
	wg.Wait()
	return results
}
func (m *Manager) Resolve(ctx context.Context, name, kind, target string) (Server, error) {
	servers, err := m.Select(name)
	if err != nil {
		return nil, err
	}
	if name != "" {
		return servers[0], nil
	}
	if len(servers) == 1 {
		return servers[0], nil
	}
	req := protocol.Message{Type: "hosts.list"}
	if kind == "job" {
		req.Type = "jobs.list"
	}
	results := Query(ctx, servers, req)
	var matches, failed []string
	for _, r := range results {
		if r.Error != "" {
			failed = append(failed, r.Server)
			continue
		}
		found := false
		if kind == "job" {
			for _, j := range r.Message.Commands {
				if j.ID == target {
					found = true
					break
				}
			}
		} else {
			_, found = r.Message.Hosts[target]
		}
		if found {
			matches = append(matches, r.Server)
		}
	}
	if len(failed) > 0 {
		return nil, fmt.Errorf("cannot resolve %s %q while servers %s are unavailable; specify --server", kind, target, strings.Join(failed, ", "))
	}
	if len(matches) == 0 {
		if kind == "job" {
			return nil, fmt.Errorf("job %q was not found in recent tasks; specify --server for an older job", target)
		}
		return nil, fmt.Errorf("host %q was not found", target)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("ambiguous %s %q on servers %s; specify --server", kind, target, strings.Join(matches, ", "))
	}
	selected, _ := m.Select(matches[0])
	return selected[0], nil
}

// Edit serializes registry mutations and replaces the file atomically.
func Edit(name string, entry *ServerConfig) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("invalid server name %q", name)
	}
	file := paths.ServersPath()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	r, err := LoadRegistry()
	if err != nil {
		return err
	}
	if entry == nil {
		if _, ok := r.Servers[name]; !ok {
			return fmt.Errorf("unknown server %q", name)
		}
		if len(r.Servers) == 1 {
			return fmt.Errorf("cannot remove the last server")
		}
		delete(r.Servers, name)
	} else {
		if _, ok := r.Servers[name]; ok {
			return fmt.Errorf("server %q already exists", name)
		}
		r.Servers[name] = *entry
	}
	if err := r.Validate(); err != nil {
		return err
	}
	data, err := yaml.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".servers-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
