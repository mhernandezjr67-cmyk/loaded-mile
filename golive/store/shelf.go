package store

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"loadedmile/golive/gather"
)

// Shelf is the last reading of the folders.
type Shelf struct {
	Root  string
	Store *Store
	mu    sync.Mutex
	book  *gather.Book
	at    time.Time
}

// Last gives it, or nil when nothing was read yet.
func (s *Shelf) Last() (*gather.Book, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.book, s.at
}

// Read reads the folders now, and keeps what changed.
func (s *Shelf) Read(ctx context.Context) error {
	b, err := gather.Read(s.Root)
	if err != nil {
		return err
	}
	n, err := s.Store.Sync(ctx, b.Points)
	if err != nil {
		return err
	}
	if n > 0 {
		slog.Info("the list changed", "points", n)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.book, s.at = b, s.Store.Now()
	return nil
}
