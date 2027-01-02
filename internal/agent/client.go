package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"slices"
	"syscall"
	"time"

	"github.com/kirg0/glci/internal/config"
)

const stopLimit = 5 * time.Second

// What connect answers on Windows when the access list of the socket refuses; fs.ErrPermission does not match it
const errSocketAccess = syscall.Errno(10013)

type Client struct {
	dir  string
	peer func(*net.UnixConn) error
}

func New(dir string) Client { return Client{dir: dir, peer: checkPeer} }

// Key returns nil and no error when there is no agent or it does not hold the key
func (c Client) Key(ctx context.Context, id [idSize]byte) ([]byte, error) {
	var reply [replySize]byte
	defer clear(reply[:])
	code, err := c.exchange(ctx, opGet, id, nil, &reply)
	switch {
	case errors.Is(err, ErrNotRunning), err == nil && code == codeMiss:
		return nil, nil
	case err != nil:
		return nil, err
	}

	return slices.Clone(reply[headSize : headSize+keySize]), nil
}

// Keep returns no error when there is no agent
func (c Client) Keep(ctx context.Context, id [idSize]byte, key []byte) error {
	if len(key) != keySize {
		return fmt.Errorf("the key is %d bytes, want %d", len(key), keySize)
	}
	var reply [replySize]byte
	_, err := c.exchange(ctx, opPut, id, key, &reply)
	if errors.Is(err, ErrNotRunning) {
		return nil
	}

	return err
}

func (c Client) Status(ctx context.Context) (Status, error) {
	var reply [replySize]byte
	code, err := c.exchange(ctx, opStatus, [idSize]byte{}, nil, &reply)
	switch {
	case err != nil:
		return Status{}, err
	case code == codeMiss:
		return Status{}, ErrNotRunning
	}

	return readStatus(reply[:]), nil
}

// Stop returns once the agent has left its lock: the next one can start
func (c Client) Stop(ctx context.Context) error {
	var reply [replySize]byte
	if _, err := c.exchange(ctx, opStop, [idSize]byte{}, nil, &reply); err != nil {
		return err
	}
	unlock, err := config.LockFile(ctx, lockPath(c.dir), stopLimit)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.Is(err, config.ErrLocked):
		return fmt.Errorf("it has wiped the keys but still runs after %s", stopLimit)
	case err != nil:
		return err
	}
	unlock()

	return nil
}

func (c Client) exchange(ctx context.Context, op byte, id [idSize]byte, key []byte, reply *[replySize]byte) (code byte, err error) {
	path := socketPath(c.dir)
	if len(path) > maxSocketPath || !config.SocketPresent(path) {
		return 0, ErrNotRunning
	}
	deadline := time.Now().Add(exchangeLimit)
	dialer := net.Dialer{Deadline: deadline}
	dialed, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		timeout, ok := errors.AsType[net.Error](err)
		switch {
		case ctx.Err() != nil:
			return 0, ctx.Err()
		case errors.Is(err, fs.ErrPermission), errors.Is(err, errSocketAccess):
			return 0, fmt.Errorf("%w (%w)", ErrStranger, err)
		case ok && timeout.Timeout():
			return 0, ErrNoAnswer
		default:
			return 0, ErrNotRunning
		}
	}
	conn, ok := dialed.(*net.UnixConn)
	defer func() { _ = dialed.Close() }()
	if !ok {
		return 0, ErrStranger
	}
	// An agent that has just ended takes its socket along
	lost := func(reason error) (byte, error) {
		switch {
		case ctx.Err() != nil:
			return 0, ctx.Err()
		case !config.SocketPresent(path):
			return 0, ErrNotRunning
		default:
			return 0, reason
		}
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return lost(ErrNoAnswer)
	}
	defer context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })()
	if err := c.peer(conn); err != nil {
		return lost(fmt.Errorf("%w (%w)", ErrStranger, err))
	}

	var request [requestSize]byte
	defer clear(request[:])
	putHead(request[:], op)
	copy(request[headSize:], id[:])
	copy(request[headSize+idSize:], key)
	if _, err := conn.Write(request[:]); err != nil {
		return lost(ErrNoAnswer)
	}
	if _, err := io.ReadFull(conn, reply[:headSize]); err != nil {
		return lost(ErrNoAnswer)
	}
	version, code, known := readHead(reply[:])
	switch {
	case !known:
		return 0, ErrProtocol
	case op == opStop && code == codeOK:
		return code, nil
	case version != protoVersion, code != codeOK && code != codeMiss:
		return 0, ErrProtocol
	}
	if _, err := io.ReadFull(conn, reply[headSize:]); err != nil {
		return lost(ErrNoAnswer)
	}

	return code, nil
}
