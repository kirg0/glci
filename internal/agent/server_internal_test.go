package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

const protocolText = "it speaks another protocol: run glci agent stop, then glci agent start"

var (
	testID  = [32]byte{0x11, 0x22, 0x33}
	testKey = bytes.Repeat([]byte{0xA5}, 32)
)

// A socket path has 103 bytes; t.TempDir holds the name of the test
func shortDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "ag")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return filepath.Join(dir, "d")
}

type running struct {
	s      *server
	ready  Status
	done   chan error
	cancel context.CancelFunc
}

func serve(t *testing.T, o Options, adjust ...func(*server)) *running {
	t.Helper()

	if o.TTL == 0 {
		o.TTL = time.Hour
	}
	s := newServer(o)
	for _, a := range adjust {
		a(s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{s: s, done: make(chan error, 1), cancel: cancel}
	ready := make(chan Status, 1)
	ended := make(chan struct{})
	go func() {
		err := s.run(ctx, func(st Status) { ready <- st })
		r.done <- err
		close(ended)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			t.Error("the agent did not end in 10 s")
		}
	})
	select {
	case r.ready = <-ready:
	case err := <-r.done:
		t.Fatalf("the agent did not start: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the agent did not become ready in 10 s")
	}

	return r
}

func (r *running) ends(t *testing.T, why string) {
	t.Helper()

	select {
	case err := <-r.done:
		if err != nil {
			t.Errorf("why: %s\nServe = %v, want nil", why, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("why: %s\nthe agent still runs after 10 s", why)
	}
}

func (r *running) stillRuns(t *testing.T, why string) {
	t.Helper()

	select {
	case err := <-r.done:
		t.Fatalf("why: %s\nthe agent ended: %v", why, err)
	case <-time.After(300 * time.Millisecond):
	}
}

func dial(t *testing.T, dir string) *net.UnixConn {
	t.Helper()

	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socketPath(dir), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}

	return conn
}

// Written apart from proto.go: a change of the layout there has to fail here
func rawRequest(version, op byte, id [32]byte, key []byte) []byte {
	frame := make([]byte, 72)
	copy(frame, "GLCA")
	frame[4], frame[5] = version, op
	copy(frame[8:40], id[:])
	copy(frame[40:], key)

	return frame
}

func ask(t *testing.T, dir string, frame []byte) []byte {
	t.Helper()

	conn := dial(t, dir)
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("reading the reply: %v", err)
	}

	return reply
}

func mustStatus(t *testing.T, c Client) Status {
	t.Helper()

	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}

	return st
}

func TestFrameSizes(t *testing.T) {
	t.Parallel()

	if requestSize != 72 || replySize != 56 {
		t.Errorf("why: ADR-0478 D9\nrequest %d, reply %d bytes, want 72 and 56", requestSize, replySize)
	}
}

func TestPutGetStatusStop(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := shortDir(t)
	before := time.Now()
	r := serve(t, Options{Dir: dir, TTL: time.Hour})
	c := New(dir)

	if key, err := c.Key(ctx, testID); key != nil || err != nil {
		t.Fatalf("Key of an empty agent = %x, %v, want nil, nil", key, err)
	}
	if err := c.Keep(ctx, testID, testKey); err != nil {
		t.Fatalf("Keep: %v", err)
	}
	key, err := c.Key(ctx, testID)
	if err != nil || !bytes.Equal(key, testKey) {
		t.Fatalf("Key = %x, %v, want the key that was put", key, err)
	}
	if key, err := c.Key(ctx, [32]byte{0x11}); key != nil || err != nil {
		t.Errorf("Key of another id = %x, %v, want nil, nil", key, err)
	}
	st := mustStatus(t, c)
	if st.PID != os.Getpid() || st.Keys != 1 {
		t.Errorf("Status = pid %d, keys %d, want %d, 1", st.PID, st.Keys, os.Getpid())
	}
	if st.Until.Before(before.Add(time.Hour-2*time.Second)) || st.Until.After(time.Now().Add(time.Hour+time.Second)) {
		t.Errorf("Status until = %v, want an hour after the start at %v", st.Until, before)
	}
	for _, short := range [][]byte{nil, testKey[:31]} {
		if err := c.Keep(ctx, testID, short); err == nil {
			t.Errorf("Keep of a key of %d bytes succeeds", len(short))
		}
	}

	if err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	next := serve(t, Options{Dir: dir})
	if st := mustStatus(t, c); st.Keys != 0 {
		t.Errorf("why: ADR-0478 D11, stop wipes the keys\nthe next agent holds %d", st.Keys)
	}
	r.ends(t, "stop ends the agent")
	next.cancel()
	next.ends(t, "SPEC §6.7, a canceled context ends the agent with no error")
	if _, err := os.Lstat(socketPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket is left behind: %v", err)
	}
}

func TestClientWithoutAnAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dirs := map[string]string{
		"no directory":  shortDir(t),
		"path too long": filepath.Join(shortDir(t), strings.Repeat("x", 120)),
	}
	stale := shortDir(t)
	leaveSocket(t, stale)
	dirs["stale socket"] = stale
	file := shortDir(t)
	if err := config.MakeOwnerOnlyDir(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(socketPath(file), []byte("zzz"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirs["a file in place of the socket"] = file

	for name, dir := range dirs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, existed := os.Lstat(dir)
			c := New(dir)
			if key, err := c.Key(ctx, testID); key != nil || err != nil {
				t.Errorf("Key = %x, %v, want nil, nil", key, err)
			}
			if err := c.Keep(ctx, testID, testKey); err != nil {
				t.Errorf("Keep = %v, want nil", err)
			}
			if _, err := c.Status(ctx); !errors.Is(err, ErrNotRunning) {
				t.Errorf("Status = %v, want ErrNotRunning", err)
			}
			if err := c.Stop(ctx); !errors.Is(err, ErrNotRunning) {
				t.Errorf("Stop = %v, want ErrNotRunning", err)
			}
			if _, now := os.Lstat(dir); errors.Is(existed, os.ErrNotExist) && !errors.Is(now, os.ErrNotExist) {
				t.Errorf("why: SPEC §24.2, only start makes the directory\nLstat(%s) = %v", dir, now)
			}
		})
	}
}

func leaveSocket(t *testing.T, dir string) {
	t.Helper()

	if err := config.MakeOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath(dir), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestServerStartsOverAStaleSocket(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	leaveSocket(t, dir)
	if !config.SocketPresent(socketPath(dir)) {
		t.Fatal("no stale socket to start over")
	}
	serve(t, Options{Dir: dir})
	if st := mustStatus(t, New(dir)); st.PID != os.Getpid() {
		t.Errorf("pid = %d", st.PID)
	}
}

func TestServerKeepsAFileThatIsNoSocket(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	if err := config.MakeOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(socketPath(dir), []byte("zzz"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := Serve(context.Background(), Options{Dir: dir, TTL: time.Hour}, func(Status) { t.Error("the agent reports ready") })
	if err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Errorf("Serve = %v, want a refusal of the file", err)
	}
	if got, err := os.ReadFile(socketPath(dir)); err != nil || string(got) != "zzz" {
		t.Errorf("the file = %q, %v, want it untouched", got, err)
	}
}

func TestServerRefusesALongSocketPath(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(filepath.Dir(shortDir(t)), strings.Repeat("x", 100))
	err := Serve(context.Background(), Options{Dir: dir, TTL: time.Hour}, func(Status) { t.Error("the agent reports ready") })
	if err == nil || !strings.Contains(err.Error(), "the limit is 103") || !strings.Contains(err.Error(), filepath.Join(dir, "agent.sock")) {
		t.Errorf("Serve = %v, want a refusal with the path and the limit of 103", err)
	}
}

func TestSecondServerIsRefused(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	serve(t, Options{Dir: dir})
	c := New(dir)
	if err := c.Keep(context.Background(), testID, testKey); err != nil {
		t.Fatal(err)
	}
	err := Serve(context.Background(), Options{Dir: dir, TTL: time.Hour}, func(Status) { t.Error("the second agent reports ready") })
	if !errors.Is(err, ErrRunning) {
		t.Fatalf("Serve = %v, want ErrRunning", err)
	}
	if st := mustStatus(t, c); st.Keys != 1 {
		t.Errorf("why: the refused start must not touch the first agent\nkeys = %d, want 1", st.Keys)
	}
}

func TestOtherVersion(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	r := serve(t, Options{Dir: dir})
	c := New(dir)
	if err := c.Keep(context.Background(), testID, testKey); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		frame []byte
		code  byte
	}{
		"get":             {frame: rawRequest(2, 1, testID, nil), code: 2},
		"put":             {frame: rawRequest(2, 2, [32]byte{7}, testKey), code: 2},
		"status":          {frame: rawRequest(2, 3, testID, nil), code: 2},
		"unknown op":      {frame: rawRequest(1, 9, testID, nil), code: 3},
		"bad magic":       {frame: append([]byte("ZZZZ"), rawRequest(1, 1, testID, nil)[4:]...), code: 3},
		"head of a newer": {frame: rawRequest(2, 1, testID, nil)[:8], code: 2},
	} {
		t.Run(name, func(t *testing.T) {
			reply := ask(t, dir, tc.frame)
			if len(reply) != 56 {
				t.Fatalf("reply is %d bytes, want 56", len(reply))
			}
			want := append([]byte("GLCA\x01"), tc.code, 0, 0)
			want = append(want, make([]byte, 48)...)
			if diff := cmp.Diff(want, reply); diff != "" {
				t.Errorf("reply (-want +got):\n%s", diff)
			}
		})
	}
	if st := mustStatus(t, c); st.Keys != 1 {
		t.Errorf("a refused put stored a key: %d keys", st.Keys)
	}

	reply := ask(t, dir, rawRequest(2, 4, [32]byte{}, nil))
	if len(reply) != 56 || reply[5] != 0 {
		t.Errorf("why: ADR-0478 D9, stop works for every version\nreply = %x", reply)
	}
	r.ends(t, "ADR-0478 D9: a newer glci stops the agent")
}

func TestTruncatedFrame(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	r := serve(t, Options{Dir: dir})
	whole := rawRequest(1, 2, testID, testKey)
	for _, n := range []int{0, 3, 8, 10, 40, 56, 71} {
		if reply := ask(t, dir, whole[:n]); len(reply) != 0 {
			t.Errorf("a put cut at %d bytes is answered with %x", n, reply)
		}
	}
	if st := mustStatus(t, New(dir)); st.Keys != 0 {
		t.Errorf("a cut put stored a key: %d keys", st.Keys)
	}
	if reply := ask(t, dir, whole); len(reply) != 56 || reply[5] != 0 {
		t.Errorf("control: the whole put is answered with %x", reply)
	}
	if st := mustStatus(t, New(dir)); st.Keys != 1 {
		t.Errorf("control: keys = %d, want 1", st.Keys)
	}
	r.stillRuns(t, "a cut frame does not end the agent")
}

func TestServerDropsASilentClient(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	serve(t, Options{Dir: dir})
	conn := dial(t, dir)
	start := time.Now()
	got, err := io.ReadAll(conn)
	took := time.Since(start)
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		t.Fatalf("why: ADR-0478 D9, 2 s per exchange on both sides\nthe server holds a silent connection for %v", took)
	}
	if len(got) != 0 || took < time.Second {
		t.Errorf("a silent client got %x after %v, want nothing after 2 s", got, took)
	}
}

func TestServerAnswersALimitedNumberOfConnections(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	var inside atomic.Int32
	release := make(chan struct{})
	r := serve(t, Options{Dir: dir}, func(s *server) {
		s.peer = func(*net.UnixConn) error {
			inside.Add(1)
			<-release

			return nil
		}
	})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	t.Cleanup(open)

	const extra = 4
	for range maxConns + extra {
		dial(t, dir)
	}
	waitFor(t, func() bool { return inside.Load() == maxConns }, "the slots are taken")
	r.stillRuns(t, "a full agent works on")
	if n := inside.Load(); n != maxConns {
		t.Errorf("%d connections are served at once, want %d", n, maxConns)
	}
	open()
	waitFor(t, func() bool { return inside.Load() == maxConns+extra }, "a freed slot serves the next connection")
}

func refusePeer(*net.UnixConn) error { return errors.New("zzz: uid 65534") }

func TestServerGivesAStrangerNoAnswer(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	var stranger atomic.Bool
	r := serve(t, Options{Dir: dir}, func(s *server) {
		s.peer = func(c *net.UnixConn) error {
			if stranger.Load() {
				return refusePeer(c)
			}

			return checkPeer(c)
		}
	})
	c := New(dir)
	if err := c.Keep(context.Background(), testID, testKey); err != nil {
		t.Fatal(err)
	}
	if reply := ask(t, dir, rawRequest(1, 1, testID, nil)); len(reply) != 56 || !bytes.Contains(reply, testKey) {
		t.Fatalf("control: the owner gets %x", reply)
	}

	stranger.Store(true)
	for name, frame := range map[string][]byte{
		"get":  rawRequest(1, 1, testID, nil),
		"put":  rawRequest(1, 2, [32]byte{5}, testKey),
		"stop": rawRequest(1, 4, [32]byte{}, nil),
	} {
		conn := dial(t, dir)
		// the server closes without reading, so the write and the read may see a reset
		_, _ = conn.Write(frame)
		got, _ := io.ReadAll(conn)
		if len(got) != 0 {
			t.Errorf("why: SPEC §24.8, a stranger gets no byte of the key\n%s is answered with %x", name, got)
		}
	}
	r.stillRuns(t, "a stranger cannot stop the agent")
	stranger.Store(false)
	if st := mustStatus(t, c); st.Keys != 1 {
		t.Errorf("a stranger stored a key: %d keys", st.Keys)
	}
}

type fakeAgent struct {
	dir      string
	mu       sync.Mutex
	received []byte
	conns    sync.WaitGroup
}

// reply nil never answers and holds the connection until the client goes
func fakeServer(t *testing.T, reply []byte) *fakeAgent {
	t.Helper()

	f := &fakeAgent{dir: shortDir(t)}
	if err := config.MakeOwnerOnlyDir(f.dir); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath(f.dir), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	f.conns.Go(func() {
		for {
			conn, err := l.AcceptUnix()
			if err != nil {
				return
			}
			f.conns.Go(func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
				buf := make([]byte, 72)
				n, _ := io.ReadFull(conn, buf)
				f.mu.Lock()
				f.received = append(f.received, buf[:n]...)
				f.mu.Unlock()
				if reply != nil {
					_, _ = conn.Write(reply)

					return
				}
				_, _ = io.Copy(io.Discard, conn)
			})
		}
	})
	t.Cleanup(func() {
		_ = l.Close()
		f.conns.Wait()
	})

	return f
}

func (f *fakeAgent) got() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()

	return bytes.Clone(f.received)
}

func rawReply(version, code byte) []byte {
	frame := make([]byte, 56)
	copy(frame, "GLCA")
	frame[4], frame[5] = version, code

	return frame
}

func TestClientSendsAStrangerNothing(t *testing.T) {
	t.Parallel()

	calls := map[string]func(c Client) error{
		"key": func(c Client) error {
			key, err := c.Key(context.Background(), testID)
			if key != nil {
				return errors.New("a key came from a stranger")
			}

			return err
		},
		"keep": func(c Client) error { return c.Keep(context.Background(), testID, testKey) },
		"status": func(c Client) error {
			_, err := c.Status(context.Background())

			return err
		},
		"stop": func(c Client) error { return c.Stop(context.Background()) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			owned := fakeServer(t, rawReply(1, 1))
			_ = call(New(owned.dir))
			waitFor(t, func() bool { return len(owned.got()) == 72 }, "control: the owner receives the request")
			if name == "keep" && !bytes.Contains(owned.got(), testKey) {
				t.Fatalf("control: the request of Keep does not hold the key: %x", owned.got())
			}

			f := fakeServer(t, rawReply(1, 0))
			err := call(Client{dir: f.dir, peer: refusePeer})
			if !errors.Is(err, ErrStranger) {
				t.Errorf("error = %v, want ErrStranger", err)
			}
			if err != nil && !strings.Contains(err.Error(), "its socket belongs to another user, or the owner is unknown") {
				t.Errorf("error text = %q", err)
			}
			if err != nil && bytes.Contains([]byte(err.Error()), testKey) {
				t.Error("the error holds the key")
			}
			time.Sleep(100 * time.Millisecond)
			if got := f.got(); len(got) != 0 {
				t.Errorf("why: SPEC §24.8, the owner is checked before the first byte\nthe stranger received %x", got)
			}
		})
	}
}

func waitFor(t *testing.T, ok func() bool, why string) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not in 5 s", why)
		}
	}
}

func TestClientAgainstAnotherProtocol(t *testing.T) {
	t.Parallel()

	replies := map[string][]byte{
		"refused version": rawReply(2, 2),
		"newer ok":        rawReply(2, 0),
		"bad request":     rawReply(1, 3),
		"bad magic":       make([]byte, 56),
	}
	for name, reply := range replies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			c := New(fakeServer(t, reply).dir)
			key, kerr := c.Key(ctx, testID)
			_, serr := c.Status(ctx)
			for call, err := range map[string]error{"Key": kerr, "Keep": c.Keep(ctx, testID, testKey), "Status": serr} {
				if !errors.Is(err, ErrProtocol) || err.Error() != protocolText {
					t.Errorf("%s = %v, want %q", call, err, protocolText)
				}
			}
			if key != nil {
				t.Errorf("Key = %x, want none", key)
			}
		})
	}

	t.Run("stop of a newer agent", func(t *testing.T) {
		t.Parallel()

		f := fakeServer(t, rawReply(9, 0)[:8])
		if err := New(f.dir).Stop(context.Background()); err != nil {
			t.Errorf("why: ADR-0478 D9, the first 8 bytes and stop never change\nStop = %v", err)
		}
	})
}

func TestClientGivesUpOnASilentAgent(t *testing.T) {
	t.Parallel()

	calls := map[string]func(ctx context.Context, c Client) error{
		"key": func(ctx context.Context, c Client) error {
			_, err := c.Key(ctx, testID)

			return err
		},
		"keep": func(ctx context.Context, c Client) error { return c.Keep(ctx, testID, testKey) },
		"status": func(ctx context.Context, c Client) error {
			_, err := c.Status(ctx)

			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := fakeServer(t, nil)
			start := time.Now()
			err := call(context.Background(), New(f.dir))
			if took := time.Since(start); !errors.Is(err, ErrNoAnswer) || took < time.Second || took > 10*time.Second {
				t.Errorf("error = %v after %v, want ErrNoAnswer after 2 s", err, took)
			}
			if err != nil && err.Error() != "it did not answer" {
				t.Errorf("error text = %q", err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(100*time.Millisecond, cancel)
			start = time.Now()
			err = call(ctx, New(f.dir))
			if took := time.Since(start); !errors.Is(err, context.Canceled) || took > 1500*time.Millisecond {
				t.Errorf("canceled call = %v after %v, want context.Canceled at once", err, took)
			}
		})
	}
}

func TestServerEndsWhenItsLifetimeIsOver(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	r := serve(t, Options{Dir: dir, TTL: 300 * time.Millisecond, Tick: 10 * time.Millisecond})
	r.ends(t, "SPEC §6.7, the process ends with its lifetime")
	if config.SocketPresent(socketPath(dir)) {
		t.Error("the socket is left behind")
	}
}

type movingClock struct{ offset atomic.Int64 }

func (c *movingClock) now() time.Time { return time.Now().Add(time.Duration(c.offset.Load())) }

// An hour between ticks: only the request itself can notice the clock
func TestRequestAheadOfTheTick(t *testing.T) {
	t.Parallel()

	t.Run("after a sleep", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		dir := shortDir(t)
		clock := &movingClock{}
		r := serve(t, Options{Dir: dir, TTL: 8 * time.Hour, Tick: time.Hour, Now: clock.now})
		c := New(dir)
		if err := c.Keep(ctx, testID, testKey); err != nil {
			t.Fatal(err)
		}
		clock.offset.Add(int64(61 * time.Second))
		if key, err := c.Key(ctx, testID); key != nil || err != nil {
			t.Errorf("why: SPEC §6.7, the keys are wiped before any answer\nKey = %x, %v, want nil, nil", key, err)
		}
		if st := mustStatus(t, c); st.Keys != 0 {
			t.Errorf("keys = %d, want 0", st.Keys)
		}
		r.stillRuns(t, "a sleep does not end the agent")
	})

	for name, call := range map[string]func(c Client) error{
		"get": func(c Client) error {
			key, err := c.Key(context.Background(), testID)
			if key != nil {
				return errors.New("an expired agent gave a key")
			}

			return err
		},
		"put": func(c Client) error { return c.Keep(context.Background(), testID, testKey) },
		"status": func(c Client) error {
			if _, err := c.Status(context.Background()); !errors.Is(err, ErrNotRunning) {
				return errors.Join(errors.New("status of an expired agent is not ErrNotRunning"), err)
			}

			return nil
		},
	} {
		t.Run("expired, "+name, func(t *testing.T) {
			t.Parallel()

			dir := shortDir(t)
			clock := &movingClock{}
			r := serve(t, Options{Dir: dir, TTL: time.Hour, Tick: time.Hour, Now: clock.now})
			c := New(dir)
			if err := c.Keep(context.Background(), testID, testKey); err != nil {
				t.Fatal(err)
			}
			clock.offset.Add(int64(2 * time.Hour))
			if err := call(c); err != nil {
				t.Error(err)
			}
			r.ends(t, "an expired agent ends at the request that finds it out")
		})
	}
}

func TestServerEndsWhenItsSocketIsGone(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	r := serve(t, Options{Dir: dir, Tick: 20 * time.Millisecond})
	r.stillRuns(t, "control: a tick with the socket in place ends nothing")
	if err := os.Remove(socketPath(dir)); err != nil {
		t.Fatal(err)
	}
	r.ends(t, "ADR-0478 D6: a key in a process nobody can reach is of no use")
}

func otherSocket(t *testing.T, path string) *net.UnixListener {
	t.Helper()

	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })

	return l
}

func TestServerLeavesTheSocketOfAnother(t *testing.T) {
	t.Parallel()

	replace := func(t *testing.T, dir string) {
		t.Helper()

		// The file system gives the modification time in steps of some milliseconds
		time.Sleep(50 * time.Millisecond)
		if err := os.Remove(socketPath(dir)); err != nil {
			t.Fatal(err)
		}
		otherSocket(t, socketPath(dir))
	}

	t.Run("at the end", func(t *testing.T) {
		t.Parallel()

		dir := shortDir(t)
		r := serve(t, Options{Dir: dir, Tick: time.Hour})
		replace(t, dir)
		r.cancel()
		r.ends(t, "canceled")
		if !config.SocketPresent(socketPath(dir)) {
			t.Error("the agent removed a socket that is not its own")
		}
	})

	t.Run("at a tick", func(t *testing.T) {
		t.Parallel()

		dir := shortDir(t)
		r := serve(t, Options{Dir: dir, Tick: 20 * time.Millisecond})
		aside := filepath.Join(filepath.Dir(dir), "n")
		time.Sleep(50 * time.Millisecond)
		otherSocket(t, aside).SetUnlinkOnClose(false)
		if err := os.Rename(aside, socketPath(dir)); err != nil {
			t.Skipf("GOOS %s does not rename over a socket: %v", runtime.GOOS, err)
		}
		r.ends(t, "its socket is no longer the one at the path")
		if !config.SocketPresent(socketPath(dir)) {
			t.Error("the agent removed a socket that is not its own")
		}
	})
}

func TestOldAgentEndsAfterItsDirectoryIsMadeAgain(t *testing.T) {
	t.Parallel()

	dir := shortDir(t)
	old := serve(t, Options{Dir: dir, Tick: 200 * time.Millisecond})
	if err := os.RemoveAll(dir); err != nil {
		t.Skipf("GOOS %s keeps the directory of a running agent: %v; the case is obligatory in the Linux job of CI", runtime.GOOS, err)
	}
	serve(t, Options{Dir: dir, Tick: 20 * time.Millisecond})
	c := New(dir)
	if err := c.Keep(context.Background(), testID, testKey); err != nil {
		t.Fatal(err)
	}
	old.ends(t, "the socket at the path is another one now")
	time.Sleep(100 * time.Millisecond)
	if st := mustStatus(t, c); st.Keys != 1 {
		t.Errorf("why: the old agent leaves the new one alone\nkeys = %d, want 1", st.Keys)
	}
}
