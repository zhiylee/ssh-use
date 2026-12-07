package sshpool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/zhiylee/ssh-use/internal/config"
)

const (
	connectAttempts   = 3
	connectRetryDelay = 250 * time.Millisecond
)

// Only connection establishment is retried. No command or SFTP request has
// been sent here, so reconnecting cannot replay a remote operation.
func dialWithRetry(ctx context.Context, host config.Host, sshConfig *ssh.ClientConfig) (*ssh.Client, error) {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		client, err := dialOnce(ctx, host, sshConfig)
		if err == nil {
			return client, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !retryableConnectionError(err) {
			return nil, err
		}
		if attempt == connectAttempts {
			return nil, fmt.Errorf("ssh connection failed after %d attempts: %w", attempt, err)
		}

		timer := time.NewTimer(connectRetryDelay << (attempt - 1))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func dialOnce(ctx context.Context, host config.Host, sshConfig *ssh.ClientConfig) (*ssh.Client, error) {
	addr := fmt.Sprintf("%s:%d", host.Addr, host.Port)
	dialer := net.Dialer{Timeout: host.ConnectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}

	// NewClientConn does not accept a context. Close its transport to interrupt
	// a stalled handshake as soon as the operation is cancelled or times out.
	stopCancellation := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancellation()
	if host.ConnectTimeout > 0 {
		if err := conn.SetDeadline(time.Now().Add(host.ConnectTimeout)); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, sshConfig)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	stopCancellation()
	if err := ctx.Err(); err != nil {
		_ = c.Close()
		return nil, err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = c.Close()
		return nil, err
	}
	return ssh.NewClient(c, chans, reqs), nil
}

func retryableConnectionError(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary())
}
