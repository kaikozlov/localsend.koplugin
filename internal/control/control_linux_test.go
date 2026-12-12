//go:build linux

package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"localsend-cli/internal/localsend"
	"localsend-cli/internal/models"
)

func uniqueAbstractPath(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("@localsend-test-%d-%s", os.Getpid(), t.Name())
}

func TestDefaultPath_UsesAbstractNamespaceOnLinux(t *testing.T) {
	path := DefaultPath(53317)
	want := fmt.Sprintf("@localsend-%d-53317", os.Getuid())
	if path != want {
		t.Fatalf("DefaultPath(53317) = %q, want %q", path, want)
	}
	if !strings.HasPrefix(path, "@") {
		t.Fatalf("expected abstract socket prefix @, got %q", path)
	}
}

func TestAbstractSocket_ExcludesConcurrentBackendAndReleasesOnClose(t *testing.T) {
	path := uniqueAbstractPath(t)
	owner, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)

	if other, err := Listen(path); !errors.Is(err, ErrBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("second backend on abstract socket was not excluded: %v", err)
	}

	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("failed contender broke active abstract socket: %v", err)
	}
	_ = conn.Close()

	owner.Close()

	replacement, err := Listen(path)
	if err != nil {
		t.Fatalf("abstract socket was not released on Close: %v", err)
	}
	replacement.Close()
}

func TestAbstractSocket_ServesScanAndReportsUnavailableWhenStopped(t *testing.T) {
	path := uniqueAbstractPath(t)
	if _, err := Scan(context.Background(), path, localsend.ScanOptions{Timeout: time.Second}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Scan on unbound abstract socket = %v, want ErrUnavailable", err)
	}

	owner, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)

	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	serverDone := make(chan error, 1)
	go func() {
		serverDone <- owner.Serve(ctx, func(_ context.Context, _ localsend.ScanOptions) (map[string]models.Announcement, error) {
			return map[string]models.Announcement{
				"192.168.1.50": {DeviceInfo: models.DeviceInfo{Alias: "Kindle"}, Port: 53317},
			}, nil
		})
	}()

	devices, err := Scan(context.Background(), path, localsend.ScanOptions{Timeout: time.Second})
	if err != nil {
		t.Fatalf("Scan over abstract socket failed: %v", err)
	}
	if got := devices["192.168.1.50"].Alias; got != "Kindle" {
		t.Fatalf("Scan returned alias %q, want %q", got, "Kindle")
	}

	stop()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("abstract socket server did not shut down")
	}

	if _, err := Scan(context.Background(), path, localsend.ScanOptions{Timeout: time.Second}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Scan after server shutdown = %v, want ErrUnavailable", err)
	}
}

func TestAbstractSocket_RejectsEmptyName(t *testing.T) {
	if owner, err := Listen("@"); err == nil {
		owner.Close()
		t.Fatal("Listen accepted empty abstract socket name")
	}
	if _, err := Scan(context.Background(), "@", localsend.ScanOptions{Timeout: time.Second}); err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("Scan must reject empty abstract socket name without ErrUnavailable, got %v", err)
	}
}

func TestAbstractSocket_ClientRejectsForeignPeerUID(t *testing.T) {
	path := uniqueAbstractPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()

	received := make(chan bool, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			received <- false
			return
		}
		defer func() { _ = conn.Close() }()
		var buf [1]byte
		n, _ := conn.Read(buf[:])
		received <- n > 0
	}()

	orig := peerUIDFunc
	peerUIDFunc = func(net.Conn) (uint32, error) {
		return uint32(os.Getuid()) + 1, nil
	}
	t.Cleanup(func() { peerUIDFunc = orig })

	_, err = Scan(context.Background(), path, localsend.ScanOptions{Timeout: time.Second})
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("Scan must reject foreign peer UID without ErrUnavailable, got %v", err)
	}
	if gotData := <-received; gotData {
		t.Fatal("Scan sent request bytes to a foreign peer before rejecting it")
	}
}

func TestAbstractSocket_ServerRejectsForeignPeerUID(t *testing.T) {
	path := uniqueAbstractPath(t)
	owner, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)

	orig := peerUIDFunc
	peerUIDFunc = func(net.Conn) (uint32, error) {
		return uint32(os.Getuid()) + 1, nil
	}

	ctx, stop := context.WithCancel(context.Background())
	scanCalled := make(chan struct{}, 1)
	serverDone := make(chan error, 1)
	go func() {
		serverDone <- owner.Serve(ctx, func(_ context.Context, _ localsend.ScanOptions) (map[string]models.Announcement, error) {
			scanCalled <- struct{}{}
			return nil, nil
		})
	}()

	conn, err := net.Dial("unix", path)
	if err != nil {
		stop()
		if serveErr := <-serverDone; serveErr != nil {
			t.Log(serveErr)
		}
		peerUIDFunc = orig
		t.Fatal(err)
	}
	_ = json.NewEncoder(conn).Encode(localsend.ScanOptions{Timeout: time.Second})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var buf [1]byte
	n, readErr := conn.Read(buf[:])
	_ = conn.Close()

	stop()
	select {
	case serveErr := <-serverDone:
		peerUIDFunc = orig
		if serveErr != nil {
			t.Fatal(serveErr)
		}
	case <-time.After(2 * time.Second):
		peerUIDFunc = orig
		t.Fatal("server did not shut down")
	}

	if n != 0 || (!errors.Is(readErr, io.EOF) && !errors.Is(readErr, syscall.ECONNRESET)) {
		t.Fatalf("expected server to close foreign connection without replying, got n=%d err=%v", n, readErr)
	}
	select {
	case <-scanCalled:
		t.Fatal("server invoked scan callback for a foreign peer UID")
	default:
	}
}

func TestFilesystemListen_ClearsInheritedSetgidBit(t *testing.T) {
	parent := t.TempDir()
	if err := syscall.Chmod(parent, 02777); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "control")
	owner, err := Listen(filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatalf("Listen inside setgid parent failed: %v", err)
	}
	owner.Close()

	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSetgid != 0 {
		t.Fatalf("newly created control directory retained setgid bit: %v", info.Mode())
	}
	if info.Mode().Perm() != 0700 {
		t.Fatalf("newly created control directory mode = %04o, want 0700", info.Mode().Perm())
	}
}
