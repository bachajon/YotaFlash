package vecu

import (
	"errors"
	"io"
	"sync"
	"time"
)

// captureSink keeps filesystem latency off the CAN receive/reply goroutine.
// Only the worker touches the file. Downloads request an exact byte boundary.
type captureSink struct {
	mu      sync.Mutex
	pending []byte
	limit   int
	err     error
	closed  bool
	file    io.WriteCloser
	wake    chan struct{}
	flush   chan chan int64
	stop    chan struct{}
	done    chan struct{}
	written int64 // owned by the worker until done closes
}

func newCaptureSink(file io.WriteCloser, limit int) *captureSink {
	s := &captureSink{file: file, limit: limit, wake: make(chan struct{}, 1), flush: make(chan chan int64), stop: make(chan struct{}), done: make(chan struct{})}
	go s.run()
	return s
}

func (s *captureSink) append(line []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.err != nil {
		return
	}
	if len(line) > s.limit-len(s.pending) {
		s.err = errors.New("capture backlog exceeded its limit; recording is incomplete")
		return
	}
	s.pending = append(s.pending, line...)
	if len(s.pending) >= 64<<10 {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *captureSink) recordError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err == nil {
		s.err = err
	}
}

func (s *captureSink) firstError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *captureSink) run() {
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	defer close(s.done)
	var spare []byte
	drain := func() {
		s.mu.Lock()
		data := s.pending
		s.pending = spare[:0]
		s.mu.Unlock()
		spare = data
		if len(data) == 0 {
			return
		}
		n, err := s.file.Write(data)
		s.written += int64(n)
		if n != len(data) && err == nil {
			err = io.ErrShortWrite
		}
		s.recordError(err)
	}
	for {
		select {
		case <-s.wake:
			drain()
		case <-t.C:
			drain()
		case reply := <-s.flush:
			drain()
			reply <- s.written
		case <-s.stop:
			drain()
			s.recordError(s.file.Close())
			return
		}
	}
}

func (s *captureSink) boundary() (int64, error) {
	reply := make(chan int64, 1)
	select {
	case s.flush <- reply:
		return <-reply, s.firstError()
	case <-s.done:
		return s.written, s.firstError()
	}
}

func (s *captureSink) close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.stop)
	}
	s.mu.Unlock()
	<-s.done
	return s.firstError()
}
