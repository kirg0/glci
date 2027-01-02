package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/kirg0/glci/internal/config"
)

const (
	tickPeriod = 10 * time.Second
	// Long enough to outlast glci agent stop, which takes the lock for a moment to see that it is free
	lockWait = 500 * time.Millisecond
	maxConns = 16
)

type Options struct {
	Dir  string
	TTL  time.Duration
	Tick time.Duration
	Now  func() time.Time
}

// Serve returns nil when it is stopped, canceled, over its lifetime or has lost its socket
func Serve(ctx context.Context, o Options, ready func(Status)) error {
	return newServer(o).run(ctx, ready)
}

type server struct {
	dir  string
	ttl  time.Duration
	tick time.Duration
	now  func() time.Time
	peer func(*net.UnixConn) error

	ring  *ring
	conns sync.WaitGroup
	once  sync.Once
	ended chan struct{}
}

func newServer(o Options) *server {
	s := &server{dir: o.Dir, ttl: o.TTL, tick: o.Tick, now: o.Now, peer: checkPeer, ended: make(chan struct{})}
	if s.tick == 0 {
		s.tick = tickPeriod
	}
	if s.now == nil {
		s.now = time.Now
	}

	return s
}

func (s *server) run(ctx context.Context, ready func(Status)) error {
	if err := config.MakeOwnerOnlyDir(s.dir); err != nil {
		return err
	}
	path := socketPath(s.dir)
	if len(path) > maxSocketPath {
		return fmt.Errorf("the path of the agent socket is %d bytes, the limit is %d: %s", len(path), maxSocketPath, path)
	}
	unlock, err := config.LockFile(ctx, lockPath(s.dir), lockWait)
	if errors.Is(err, config.ErrLocked) {
		return ErrRunning
	}
	if err != nil {
		return err
	}
	defer unlock()

	if err := config.RemoveSocket(path); err != nil {
		return err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	// The socket at path may belong to another agent by the time this one ends
	l.SetUnlinkOnClose(false)
	mine, err := config.SocketMark(path)
	if err != nil {
		_ = l.Close()

		return err
	}

	s.ring = newRing(s.now, s.ttl)
	failed := make(chan error, 1)
	s.conns.Go(func() { failed <- s.accept(l) })
	defer func() {
		s.ring.close()
		_ = l.Close()
		if mine() {
			_ = config.RemoveSocket(path)
		}
		s.conns.Wait()
	}()

	ready(s.status(0))
	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.ended:
			return nil
		case err := <-failed:
			return err
		case <-ticker.C:
			if _, alive := s.ring.count(); !alive || !mine() {
				return nil
			}
		}
	}
}

func (s *server) status(keys int) Status {
	return Status{PID: os.Getpid(), Keys: keys, Until: s.ring.until()}
}

func (s *server) end() { s.once.Do(func() { close(s.ended) }) }

func (s *server) accept(l *net.UnixListener) error {
	slots := make(chan struct{}, maxConns)
	for {
		slots <- struct{}{}
		conn, err := l.AcceptUnix()
		if err != nil {
			return err
		}
		s.conns.Go(func() {
			defer func() { <-slots }()
			s.answer(conn)
		})
	}
}

func (s *server) answer(conn *net.UnixConn) {
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(exchangeLimit)); err != nil {
		return
	}
	if err := s.peer(conn); err != nil {
		return
	}

	var request [requestSize]byte
	var reply [replySize]byte
	defer func() {
		clear(request[:])
		clear(reply[:])
	}()
	if _, err := io.ReadFull(conn, request[:headSize]); err != nil {
		return
	}
	version, op, ok := readHead(request[:])
	switch {
	case !ok:
		s.replyHead(conn, codeBadRequest)
		return
	case op == opStop:
		s.ring.close()
		s.replyHead(conn, codeOK)
		s.end()
		return
	case version != protoVersion:
		s.replyHead(conn, codeVersion)
		return
	}
	if _, err := io.ReadFull(conn, request[headSize:]); err != nil {
		return
	}

	id := [idSize]byte(request[headSize : headSize+idSize])
	code, found, alive := codeOK, true, true
	switch op {
	case opGet:
		found, alive = s.ring.get(id, reply[headSize:headSize+keySize])
	case opPut:
		alive = s.ring.put(id, request[headSize+idSize:])
	case opStatus:
		var keys int
		keys, alive = s.ring.count()
		s.status(keys).put(reply[:])
	default:
		code = codeBadRequest
	}
	if !found || !alive {
		code = codeMiss
	}
	putHead(reply[:], code)
	_, _ = conn.Write(reply[:])
	if !alive {
		s.end()
	}
}

// replyHead answers a frame whose length its sender alone knows, then reads the rest of it: closed with bytes unread,
// the connection is reset and the answer can be lost
func (s *server) replyHead(conn *net.UnixConn, code byte) {
	var reply [replySize]byte
	putHead(reply[:], code)
	if _, err := conn.Write(reply[:]); err != nil {
		return
	}
	var rest [requestSize]byte
	defer clear(rest[:])
	for {
		if _, err := conn.Read(rest[:]); err != nil {
			return
		}
	}
}
