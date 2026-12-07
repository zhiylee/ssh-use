package sshpool

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestExecuteRetriesHandshakeEOF(t *testing.T) {
	var attempts, executions atomic.Int32
	fixture := newSSHFixtureWithHandler(t, func(conn net.Conn, cfg *ssh.ServerConfig) {
		if attempts.Add(1) < 3 {
			closeBeforeHandshake(conn)
			return
		}
		handleCountedExec(conn, cfg, &executions, false)
	})
	p := New()
	t.Cleanup(p.CloseAllIdle)
	var stdout bytes.Buffer
	result, err := p.Execute(context.Background(), ExecOptions{
		HostName: "test", ResolvedHost: fixture.host, Command: "ok",
		Stdout: func(data []byte) { stdout.Write(data) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.RemoteExitCode == nil || *result.RemoteExitCode != 0 || stdout.String() != "out\n" {
		t.Fatalf("result=%#v stdout=%q", result, stdout.String())
	}
	if attempts.Load() != 3 || executions.Load() != 1 {
		t.Fatalf("connections=%d executions=%d", attempts.Load(), executions.Load())
	}
}

func TestExecuteStopsAfterConnectionAttempts(t *testing.T) {
	var attempts atomic.Int32
	fixture := newSSHFixtureWithHandler(t, func(conn net.Conn, _ *ssh.ServerConfig) {
		attempts.Add(1)
		closeBeforeHandshake(conn)
	})
	_, err := New().Execute(context.Background(), ExecOptions{HostName: "test", ResolvedHost: fixture.host, Command: "ok"})
	if !errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "after 3 attempts") {
		t.Fatalf("err=%v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("connections=%d, want 3", attempts.Load())
	}
}

func TestExecuteDoesNotRetryPermanentHandshakeFailure(t *testing.T) {
	for _, name := range []string{"authentication", "host_key", "algorithms"} {
		t.Run(name, func(t *testing.T) {
			var attempts atomic.Int32
			fixture := newSSHFixtureWithHandler(t, func(conn net.Conn, cfg *ssh.ServerConfig) {
				attempts.Add(1)
				serverConfig := *cfg
				if name == "authentication" {
					serverConfig.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
						return nil, errors.New("unauthorized")
					}
				}
				if name == "algorithms" {
					serverConfig.KeyExchanges = []string{"unsupported-kex"}
				}
				handleTestSSHConn(conn, &serverConfig)
			})
			if name == "host_key" {
				if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := New().Execute(context.Background(), ExecOptions{HostName: "test", ResolvedHost: fixture.host, Command: "ok"})
			if err == nil {
				t.Fatal("expected handshake failure")
			}
			switch name {
			case "authentication":
				if !strings.Contains(err.Error(), "unable to authenticate") {
					t.Fatalf("err=%v", err)
				}
			case "host_key":
				var keyErr *knownhosts.KeyError
				if !errors.As(err, &keyErr) {
					t.Fatalf("err=%v", err)
				}
			case "algorithms":
				var algorithmErr *ssh.AlgorithmNegotiationError
				if !errors.As(err, &algorithmErr) {
					t.Fatalf("err=%v", err)
				}
			}
			if attempts.Load() != 1 {
				t.Fatalf("connections=%d, want 1", attempts.Load())
			}
		})
	}
}

func TestExecuteDoesNotRetryStartedCommand(t *testing.T) {
	var attempts, executions atomic.Int32
	fixture := newSSHFixtureWithHandler(t, func(conn net.Conn, cfg *ssh.ServerConfig) {
		attempts.Add(1)
		handleCountedExec(conn, cfg, &executions, true)
	})
	p := New()
	t.Cleanup(p.CloseAllIdle)
	result, err := p.Execute(context.Background(), ExecOptions{HostName: "test", ResolvedHost: fixture.host, Command: "ok"})
	if err == nil || result.RemoteExitCode != nil {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	if attempts.Load() != 1 || executions.Load() != 1 {
		t.Fatalf("connections=%d executions=%d", attempts.Load(), executions.Load())
	}
}

func TestExecuteCancelsStalledHandshake(t *testing.T) {
	for _, name := range []string{"cancelled", "timeout"} {
		t.Run(name, func(t *testing.T) {
			var attempts atomic.Int32
			accepted := make(chan net.Conn, 1)
			fixture := newSSHFixtureWithHandler(t, func(conn net.Conn, _ *ssh.ServerConfig) {
				attempts.Add(1)
				defer conn.Close()
				accepted <- conn
				_, _ = io.Copy(io.Discard, conn)
			})
			fixture.host.ConnectTimeout = 10 * time.Second
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := New().Execute(ctx, ExecOptions{HostName: "test", ResolvedHost: fixture.host, Command: "ok"})
				result <- err
			}()
			select {
			case conn := <-accepted:
				t.Cleanup(func() { _ = conn.Close() })
			case <-time.After(2 * time.Second):
				t.Fatal("SSH connection was not accepted")
			}
			wantErr := ErrTimeout
			if name == "cancelled" {
				cancel()
				wantErr = ErrCancelled
			}
			select {
			case err := <-result:
				if !errors.Is(err, wantErr) {
					t.Fatalf("err=%v, want %v", err, wantErr)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("context did not interrupt the handshake")
			}
			if attempts.Load() != 1 {
				t.Fatalf("connections=%d, want 1", attempts.Load())
			}
		})
	}
}

func TestExecuteDeadlineDuringConnectBackoff(t *testing.T) {
	var attempts atomic.Int32
	fixture := newSSHFixtureWithHandler(t, func(conn net.Conn, _ *ssh.ServerConfig) {
		attempts.Add(1)
		closeBeforeHandshake(conn)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := New().Execute(ctx, ExecOptions{HostName: "test", ResolvedHost: fixture.host, Command: "ok"})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err=%v, want %v", err, ErrTimeout)
	}
	if attempts.Load() != 1 {
		t.Fatalf("connections=%d, want 1", attempts.Load())
	}
}

func TestSFTPUploadRetriesConnectionBeforeWriting(t *testing.T) {
	var attempts atomic.Int32
	fixture := newSSHFixtureWithHandler(t, func(conn net.Conn, cfg *ssh.ServerConfig) {
		if attempts.Add(1) == 1 {
			closeBeforeHandshake(conn)
			return
		}
		handleTestSSHConn(conn, cfg)
	})
	p := New()
	t.Cleanup(p.CloseAllIdle)
	data := []byte("upload once")
	destination := filepath.Join(t.TempDir(), "upload")
	result, err := p.Upload(context.Background(), UploadOptions{
		HostName: "test", ResolvedHost: fixture.host, RemotePath: destination,
		Reader: bytes.NewReader(data),
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) || result.Bytes != int64(len(data)) || attempts.Load() != 2 {
		t.Fatalf("data=%q result=%#v connections=%d", got, result, attempts.Load())
	}
}

func TestRetryableConnectionError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"eof", fmt.Errorf("ssh: handshake failed: %w", io.EOF), true},
		{"unexpected_eof", io.ErrUnexpectedEOF, true},
		{"reset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, true},
		{"refused", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, true},
		{"broken_pipe", syscall.EPIPE, true},
		{"timeout", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, true},
		{"temporary_dns", &net.DNSError{IsTemporary: true}, true},
		{"unknown_host", &net.DNSError{IsNotFound: true}, false},
		{"cancelled", context.Canceled, false},
		{"authentication", errors.New("ssh: unable to authenticate"), false},
		{"host_key", fmt.Errorf("ssh: handshake failed: %w", &knownhosts.KeyError{}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryableConnectionError(tc.err); got != tc.want {
				t.Fatalf("retryableConnectionError(%v)=%v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func closeBeforeHandshake(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	_, _ = bufio.NewReader(conn).ReadString('\n')
}

func handleCountedExec(conn net.Conn, cfg *ssh.ServerConfig, executions *atomic.Int32, disconnect bool) {
	defer conn.Close()
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)
	for ch := range chans {
		if ch.ChannelType() != "session" {
			_ = ch.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		channel, requests, err := ch.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer channel.Close()
			for req := range requests {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				executions.Add(1)
				_ = req.Reply(true, nil)
				if disconnect {
					_ = sshConn.Close()
					return
				}
				_, _ = channel.Write([]byte("out\n"))
				sendExitStatus(channel, 0)
				return
			}
		}()
	}
}
