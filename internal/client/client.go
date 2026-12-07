// Package client manages named, independent connections to the same Gateway API.
package client

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/zhiylee/ssh-use/internal/gateway"
	"github.com/zhiylee/ssh-use/internal/paths"
	"github.com/zhiylee/ssh-use/internal/protocol"
	"golang.org/x/sys/unix"
)

type Server interface {
	Name() string
	Endpoint() string
	Request(context.Context, protocol.Message) (protocol.Message, error)
	Connect(context.Context) (protocol.Connection, error)
}

type Client struct {
	name, role string
	spec       ServerConfig
	mu         sync.Mutex
	cfg        gateway.ClientConfig
	ready      bool
}

func (c *Client) Name() string { return c.name }
func (c *Client) Endpoint() string {
	if c.spec.Local {
		return "unix://" + paths.SocketPath()
	}
	file := c.spec.Agent
	if file == "" {
		file = c.spec.Admin
	}
	cfg, err := gateway.LoadClient(file)
	if err != nil {
		return "unconfigured"
	}
	return cfg.Endpoint
}
func (c *Client) configFile() string {
	if c.spec.Local {
		return filepath.Join(paths.LocalServerDir(), c.role, "client.yaml")
	}
	if c.role == "admin" {
		return c.spec.Admin
	}
	return c.spec.Agent
}
func (c *Client) prepare(ctx context.Context) (gateway.ClientConfig, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ready {
		return c.cfg, nil
	}
	if c.spec.Local {
		if err := gateway.EnsureLocal(); err != nil {
			return c.cfg, err
		}
	}
	file := c.configFile()
	if file == "" {
		return c.cfg, fmt.Errorf("server %s has no %s credential configured", c.name, c.role)
	}
	cfg, err := gateway.LoadClient(file)
	if err != nil {
		return cfg, fmt.Errorf("server %s: %w", c.name, err)
	}
	if !c.spec.Local {
		other := c.spec.Admin
		if c.role == "admin" {
			other = c.spec.Agent
		}
		if other != "" {
			if peer, err := gateway.LoadClient(other); err == nil && peer.Endpoint != cfg.Endpoint {
				return cfg, fmt.Errorf("server %s has agent/admin bundles for different endpoints", c.name)
			}
		}
	}
	if c.spec.Local {
		cfg.Endpoint = "unix://" + paths.SocketPath()
		if err := ensureLocal(ctx, cfg); err != nil {
			return cfg, err
		}
	}
	c.cfg, c.ready = cfg, true
	return cfg, nil
}
func (c *Client) Request(ctx context.Context, msg protocol.Message) (protocol.Message, error) {
	cfg, err := c.prepare(ctx)
	if err != nil {
		return protocol.Message{}, err
	}
	return gateway.Request(ctx, cfg, msg)
}
func (c *Client) Connect(ctx context.Context) (protocol.Connection, error) {
	cfg, err := c.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.Dial(cfg)
}

var startDaemonFn = startDaemon

func ensureLocal(ctx context.Context, cfg gateway.ClientConfig) error {
	if err := os.MkdirAll(paths.RuntimeDir(), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(paths.RuntimeDir(), "start.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Nonblocking acquisition keeps cancellation effective while another client starts it.
	for {
		if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
			break
		}
		if err != unix.EWOULDBLOCK && err != unix.EAGAIN {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	if conn, err := net.DialTimeout("unix", paths.SocketPath(), 200*time.Millisecond); err == nil {
		conn.Close()
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if _, err := gateway.Request(probeCtx, cfg, protocol.Message{Type: "ping"}); err != nil {
			return fmt.Errorf("local server is not ready for protocol v%d; restart/upgrade it: %w", gateway.Version, err)
		}
		return nil
	}
	if err := startDaemonFn(); err != nil {
		return err
	}
	readyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		probeCtx, stop := context.WithTimeout(readyCtx, 250*time.Millisecond)
		_, err := gateway.Request(probeCtx, cfg, protocol.Message{Type: "ping"})
		stop()
		if err == nil {
			return nil
		}
		select {
		case <-readyCtx.Done():
			return fmt.Errorf("local server did not become ready; see %s: %w", paths.LogPath(), readyCtx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}
func startDaemon() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(paths.LogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "daemon")
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
