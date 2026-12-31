// Package listen is the plain socket hospitals send HL7 messages to (MLLP). Every message
// gets its answer only after it is safe in the database, so nothing is lost when either
// side falls over in between: the hospital sends it again.
package listen

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"loadedmile/hospital/hl7"
	"loadedmile/hospital/store"
)

// Server takes messages in.
type Server struct {
	Store *store.Store
	// Most is how many lines may be open at once. A hospital keeps one or two.
	Most int
	Idle time.Duration // a line nobody spoke on for so long is closed

	mu    sync.Mutex
	conns map[net.Conn]bool // whether it is in the middle of a message
	done  bool
	wait  sync.WaitGroup
}

// Serve answers until Close.
func (s *Server) Serve(l net.Listener) error {
	if s.Most == 0 {
		s.Most = 64
	}
	if s.Idle == 0 {
		s.Idle = 24 * time.Hour
	}
	s.conns = map[net.Conn]bool{}
	for {
		c, err := l.Accept()
		if err != nil {
			s.mu.Lock()
			done := s.done
			s.mu.Unlock()
			if done {
				return nil
			}
			var t interface{ Temporary() bool }
			if errors.As(err, &t) && t.Temporary() {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return err
		}
		s.mu.Lock()
		if s.done || len(s.conns) >= s.Most {
			s.mu.Unlock()
			c.Close()
			continue
		}
		s.conns[c] = false
		s.wait.Add(1)
		s.mu.Unlock()
		go s.line(c)
	}
}

// Close ends every line that is not in the middle of a message, and waits for the others.
func (s *Server) Close(l net.Listener) {
	s.mu.Lock()
	s.done = true
	for c, busy := range s.conns {
		if !busy {
			c.Close()
		}
	}
	s.mu.Unlock()
	l.Close()
	s.wait.Wait()
}

func (s *Server) busy(c net.Conn, on bool) (goOn bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conns[c] = on
	return !s.done
}

func (s *Server) line(c net.Conn) {
	defer s.wait.Done()
	defer func() {
		c.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}()
	r := bufio.NewReaderSize(c, 64<<10)
	for {
		c.SetReadDeadline(time.Now().Add(s.Idle)) //nolint:errcheck // a dead line fails at the next read
		b, err := hl7.ReadFrame(r)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				slog.Warn("a hospital's line ended", "from", c.RemoteAddr().String(), "error", err)
			}
			return
		}
		if !s.busy(c, true) {
			return // not answered, so it comes again
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		a, err := Answer(ctx, s.Store, b)
		cancel()
		if err != nil {
			// A fault here. Without an answer the hospital keeps the message and tries again.
			slog.Error("a message could not be kept", "error", err)
			return
		}
		c.SetWriteDeadline(time.Now().Add(30 * time.Second)) //nolint:errcheck // a dead line fails at the write
		if hl7.WriteFrame(c, a) != nil {
			return
		}
		if !s.busy(c, false) {
			return
		}
	}
}

// Answer keeps one message and writes the answer for the hospital. An error means that it
// was not kept and should come again.
func Answer(ctx context.Context, s *store.Store, b []byte) ([]byte, error) {
	id := make([]byte, 8)
	rand.Read(id) //nolint:errcheck // it never fails
	ack := func(m *hl7.Message, code, text string) []byte {
		return hl7.Ack(m, code, text, "LM"+hex.EncodeToString(id), s.Now().In(s.Zone))
	}
	m, err := hl7.Parse(b)
	if err != nil {
		if err := s.Stranger(ctx, "a message that can not be read"); err != nil {
			return nil, err
		}
		return ack(nil, hl7.Error, err.Error()), nil
	}
	h, from, err := s.Whose(ctx, m)
	if err != nil {
		return nil, err
	}
	if h == nil {
		if err := s.Stranger(ctx, from); err != nil {
			return nil, err
		}
		return ack(m, hl7.Reject, "The sender "+from+" is not set up here."), nil
	}
	t, err := s.Message(ctx, h, m)
	if err != nil {
		return nil, err
	}
	if t.What == "bad" {
		return ack(m, hl7.Error, t.Why), nil
	}
	return ack(m, hl7.Accept, ""), nil
}
