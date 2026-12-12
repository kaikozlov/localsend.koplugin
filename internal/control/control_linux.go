//go:build linux

package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
)

// DefaultPath uses the Linux abstract Unix socket namespace so the control
// endpoint has no filesystem state and is immune to /tmp permission rewrites
// (such as Kindle's framework.conf chmod -R g=u sweep).
func DefaultPath(port int) string {
	return fmt.Sprintf("@localsend-%d-%d", os.Getuid(), port)
}

func isAbstractPath(path string) bool {
	return strings.HasPrefix(path, "@")
}

var peerUIDFunc = peerUID

func peerUID(conn net.Conn) (uint32, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("control connection is not a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("inspect control peer credentials: %w", err)
	}
	var (
		cred    *syscall.Ucred
		sockErr error
	)
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, fmt.Errorf("inspect control peer credentials: %w", err)
	}
	if sockErr != nil {
		return 0, fmt.Errorf("read control peer credentials: %w", sockErr)
	}
	return cred.Uid, nil
}

func verifyPeerCred(conn net.Conn) error {
	uid, err := peerUIDFunc(conn)
	if err != nil {
		return err
	}
	if uid != uint32(os.Getuid()) {
		return errors.New("control socket peer is not owned by the current user")
	}
	return nil
}

func listenAbstract(path string) (*Server, error) {
	if len(path) <= 1 {
		return nil, fmt.Errorf("invalid abstract control socket name: %q", path)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("listen on private control socket: %w", err)
	}
	return &Server{listener: listener}, nil
}

func dialAbstract(ctx context.Context, path string) (net.Conn, error) {
	if len(path) <= 1 {
		return nil, fmt.Errorf("invalid abstract control socket name: %q", path)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return nil, err
	}
	if err := verifyPeerCred(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}
