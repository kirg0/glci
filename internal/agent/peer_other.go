//go:build !(darwin || linux || windows)

package agent

import (
	"errors"
	"net"
)

func checkPeer(*net.UnixConn) error { return errors.ErrUnsupported }
