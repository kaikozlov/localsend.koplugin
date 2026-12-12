//go:build !linux

package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// DefaultPath separates users and configured ports, including standalone CLI use.
func DefaultPath(port int) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("localsend-%d-%d", os.Getuid(), port), "control.sock")
}

func isAbstractPath(string) bool {
	return false
}

func verifyPeerCred(net.Conn) error {
	return nil
}

func listenAbstract(string) (*Server, error) {
	return nil, errors.New("abstract unix sockets are only supported on Linux")
}

func dialAbstract(context.Context, string) (net.Conn, error) {
	return nil, errors.New("abstract unix sockets are only supported on Linux")
}
