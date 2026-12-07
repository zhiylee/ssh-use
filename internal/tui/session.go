package tui

import (
	"context"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zhiylee/ssh-use/internal/client"
	"github.com/zhiylee/ssh-use/internal/protocol"
)

type serverEvent struct {
	server  string
	message protocol.Message
}
type subscription struct {
	ctx    context.Context
	cancel context.CancelFunc
	events chan serverEvent
	wg     sync.WaitGroup
}

func subscribe(servers []client.Server) *subscription {
	ctx, cancel := context.WithCancel(context.Background())
	sub := &subscription{ctx: ctx, cancel: cancel, events: make(chan serverEvent, 256)}
	for _, server := range servers {
		sub.wg.Add(1)
		go sub.run(server)
	}
	return sub
}
func (s *subscription) emit(name string, msg protocol.Message) bool {
	select {
	case s.events <- serverEvent{name, msg}:
		return true
	case <-s.ctx.Done():
		return false
	}
}
func (s *subscription) run(server client.Server) {
	defer s.wg.Done()
	for s.ctx.Err() == nil {
		conn, err := server.Connect(s.ctx)
		if err == nil {
			stop := context.AfterFunc(s.ctx, func() { conn.Close() })
			err = conn.Send(protocol.Message{Type: "subscribe_events"})
			for err == nil {
				var msg protocol.Message
				msg, err = conn.Receive()
				if err == nil && !s.emit(server.Name(), msg) {
					break
				}
			}
			stop()
			conn.Close()
		}
		if s.ctx.Err() != nil {
			return
		}
		if err != nil {
			s.emit(server.Name(), protocol.Message{Type: "stream.error", Error: err.Error()})
		}
		timer := time.NewTimer(3 * time.Second)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (s *subscription) Close() { s.cancel(); s.wg.Wait() }

type requestResult struct {
	seq     int
	results []client.Result
}
type refreshResult struct {
	server  string
	seq     int
	message protocol.Message
	err     error
}

func (a *app) startRequest(names []string, req protocol.Message) tea.Cmd {
	if a.busy {
		return nil
	}
	backends := make([]client.Server, 0, len(names))
	for _, name := range names {
		if s := a.servers[name]; s != nil {
			backends = append(backends, s.backend)
		}
	}
	if len(backends) == 0 {
		return nil
	}
	a.busy = true
	a.requestSeq++
	seq := a.requestSeq
	return func() tea.Msg { return requestResult{seq, client.Query(context.Background(), backends, req)} }
}
func (a *app) refresh(name string) tea.Cmd {
	s := a.servers[name]
	if s.refreshing {
		s.refreshQueued = true
		return nil
	}
	s.refreshing = true
	s.refreshSeq++
	seq := s.refreshSeq
	backend := s.backend
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		msg, err := backend.Request(ctx, protocol.Message{Type: "snapshot"})
		return refreshResult{name, seq, msg, err}
	}
}
