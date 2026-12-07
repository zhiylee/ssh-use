package daemon

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/zhiylee/ssh-use/internal/gateway"
	"github.com/zhiylee/ssh-use/internal/paths"
)

type Options struct{ Listen, CertFile, KeyFile, AuthFile string }

func RunLocal(ctx context.Context) error {
	if err := gateway.EnsureLocal(); err != nil {
		return err
	}
	dir := paths.LocalServerDir()
	return Run(ctx, Options{Listen: "unix://" + paths.SocketPath(), CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key"), AuthFile: filepath.Join(dir, "auth.yaml")})
}

// Run serves one Gateway implementation. The listener is the only difference
// between a managed local instance and a network-accessible instance.
func Run(ctx context.Context, opts Options) error {
	cert, err := tls.LoadX509KeyPair(opts.CertFile, opts.KeyFile)
	if err != nil {
		return err
	}
	if _, err := gateway.LoadAuth(opts.AuthFile); err != nil {
		return err
	}
	unlock, err := lockInstance()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := newServer()
	if err != nil {
		return err
	}
	defer s.audit.Close()
	if !s.cfg.AuditEnabled() {
		return fmt.Errorf("server requires audit.enabled for durable task records")
	}
	if err := s.audit.MarkInterrupted(ctx); err != nil {
		return err
	}
	network, addr := "tcp", opts.Listen
	if strings.HasPrefix(addr, "unix://") {
		network, addr = "unix", strings.TrimPrefix(addr, "unix://")
		if err := os.MkdirAll(filepath.Dir(addr), 0700); err != nil {
			return err
		}
		if conn, err := net.Dial("unix", addr); err == nil {
			conn.Close()
			return fmt.Errorf("server already listening at %s", addr)
		}
		if err := os.Remove(addr); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	listener, err := net.Listen(network, addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	if network == "unix" {
		defer os.Remove(addr)
		if err := os.Chmod(addr, 0600); err != nil {
			return err
		}
	}
	return serveRPC(ctx, listener, s, opts.AuthFile, cert)
}
