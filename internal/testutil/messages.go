// Package testutil supplies typed in-memory message sessions for service tests.
package testutil

import (
	"encoding/json"
	"io"
	"os"
	"sync"
	"time"

	"github.com/zhiylee/ssh-use/internal/protocol"
	"github.com/zhiylee/ssh-use/internal/rpcpb"
	"google.golang.org/protobuf/proto"
)

func clone(m protocol.Message) protocol.Message {
	return *protocol.FromWireMessage(proto.Clone(protocol.ToWireMessage(&m)).(*rpcpb.Message))
}

type Messages struct{ Items []protocol.Message }

func (m *Messages) Send(v protocol.Message) error { m.Items = append(m.Items, clone(v)); return nil }
func (m *Messages) Receive() (protocol.Message, error) {
	if len(m.Items) == 0 {
		return protocol.Message{}, io.EOF
	}
	v := m.Items[0]
	m.Items = m.Items[1:]
	return v, nil
}
func (m *Messages) Reset()         { m.Items = nil }
func (m *Messages) Bytes() []byte  { b, _ := json.Marshal(m.Items); return b }
func (m *Messages) String() string { return string(m.Bytes()) }

type pipe struct {
	done chan struct{}
	once sync.Once
}
type Conn struct {
	p        *pipe
	in, out  chan protocol.Message
	mu       sync.Mutex
	deadline time.Time
}

func Pipe() (*Conn, *Conn) {
	p := &pipe{done: make(chan struct{})}
	a, b := make(chan protocol.Message), make(chan protocol.Message)
	return &Conn{p: p, in: a, out: b}, &Conn{p: p, in: b, out: a}
}
func (c *Conn) timer() (<-chan time.Time, func()) {
	c.mu.Lock()
	d := c.deadline
	c.mu.Unlock()
	if d.IsZero() {
		return nil, func() {}
	}
	t := time.NewTimer(time.Until(d))
	return t.C, func() { t.Stop() }
}
func (c *Conn) Send(v protocol.Message) error {
	deadline, stop := c.timer()
	defer stop()
	select {
	case c.out <- clone(v):
		return nil
	case <-c.p.done:
		return io.EOF
	case <-deadline:
		return os.ErrDeadlineExceeded
	}
}
func (c *Conn) Receive() (protocol.Message, error) {
	deadline, stop := c.timer()
	defer stop()
	select {
	case v := <-c.in:
		return v, nil
	case <-c.p.done:
		return protocol.Message{}, io.EOF
	case <-deadline:
		return protocol.Message{}, os.ErrDeadlineExceeded
	}
}
func (c *Conn) SetDeadline(d time.Time) error { c.mu.Lock(); c.deadline = d; c.mu.Unlock(); return nil }
func (c *Conn) Close() error                  { c.p.once.Do(func() { close(c.p.done) }); return nil }
