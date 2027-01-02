package agent

import (
	"encoding/binary"
	"errors"
	"time"
)

const (
	magic        = "GLCA"
	protoVersion = 1

	headSize    = 8
	idSize      = 32
	keySize     = 32
	requestSize = headSize + idSize + keySize
	replySize   = headSize + keySize + 4 + 4 + 8

	exchangeLimit = 2 * time.Second
)

const (
	opGet    byte = 1
	opPut    byte = 2
	opStatus byte = 3
	opStop   byte = 4
)

const (
	codeOK         byte = 0
	codeMiss       byte = 1
	codeVersion    byte = 2
	codeBadRequest byte = 3
)

var (
	ErrNotRunning = errors.New("glci agent is not running")
	ErrRunning    = errors.New("glci agent is already running")
	ErrStranger   = errors.New("its socket belongs to another user, or the owner is unknown")
	ErrNoAnswer   = errors.New("it did not answer")
	ErrProtocol   = errors.New("it speaks another protocol: run glci agent stop, then glci agent start")
)

type Status struct {
	PID   int
	Keys  int
	Until time.Time
}

// The head and opStop never change, whatever the version: a new glci must be able to stop any older agent
func putHead(frame []byte, kind byte) {
	copy(frame, magic)
	frame[4], frame[5] = protoVersion, kind
}

func readHead(frame []byte) (version, kind byte, ok bool) {
	return frame[4], frame[5], string(frame[:4]) == magic
}

func (s Status) put(frame []byte) {
	binary.BigEndian.PutUint32(frame[headSize+keySize:], uint32(s.PID))
	binary.BigEndian.PutUint32(frame[headSize+keySize+4:], uint32(s.Keys))
	binary.BigEndian.PutUint64(frame[headSize+keySize+8:], uint64(s.Until.Unix()))
}

func readStatus(frame []byte) Status {
	return Status{
		PID:   int(binary.BigEndian.Uint32(frame[headSize+keySize:])),
		Keys:  int(binary.BigEndian.Uint32(frame[headSize+keySize+4:])),
		Until: time.Unix(int64(binary.BigEndian.Uint64(frame[headSize+keySize+8:])), 0),
	}
}
