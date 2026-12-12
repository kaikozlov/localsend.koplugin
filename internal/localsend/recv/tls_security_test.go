package recv

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localsend-cli/internal/localsend"
	lsutils "localsend-cli/internal/localsend/utils"
	"localsend-cli/internal/models"
)

func TestFileReceiver_HTTPSRequiresClientCertificate(t *testing.T) {
	tmp := t.TempDir()
	serverCert, err := lsutils.GenAndSaveTLScert(filepath.Join(tmp, "server.key"), filepath.Join(tmp, "server.crt"))
	if err != nil {
		t.Fatal(err)
	}
	clientCert, err := lsutils.GenAndSaveTLScert(filepath.Join(tmp, "client.key"), filepath.Join(tmp, "client.crt"))
	if err != nil {
		t.Fatal(err)
	}
	fr := NewFileReceiver("Test Device", tmp, false)
	if err := fr.Init(); err != nil {
		t.Fatal(err)
	}
	fr.supportHttps = true
	fr.cert = serverCert
	fr.SetListenAddr("127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("receiver failed: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("receiver did not stop")
		}
	})
	select {
	case <-fr.Ready():
	case <-time.After(3 * time.Second):
		t.Fatal("receiver did not become ready")
	}
	addr := fr.ListenAddr()

	withoutCert := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if resp, err := withoutCert.Get(fmt.Sprintf("https://%s/api/localsend/v2/info", addr)); err == nil {
		_ = resp.Body.Close()
		t.Fatal("HTTPS receiver accepted a client without a certificate")
	}

	withCert := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
			Certificates:       []tls.Certificate{clientCert},
		},
	}}
	resp, err := withCert.Get(fmt.Sprintf("https://%s/api/localsend/v2/info", addr))
	if err != nil {
		t.Fatalf("HTTPS receiver rejected certificate-bearing client: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; want 200", resp.StatusCode)
	}
}

func TestFileReceiver_HTTPSVerifiesClaimedFingerprintAgainstClientCert(t *testing.T) {
	tmp := t.TempDir()
	serverCert, err := lsutils.GenAndSaveTLScert(filepath.Join(tmp, "server.key"), filepath.Join(tmp, "server.crt"))
	if err != nil {
		t.Fatal(err)
	}
	clientCert, err := lsutils.GenAndSaveTLScert(filepath.Join(tmp, "client.key"), filepath.Join(tmp, "client.crt"))
	if err != nil {
		t.Fatal(err)
	}
	clientFingerprint, err := lsutils.CertificateFingerprint(clientCert)
	if err != nil {
		t.Fatal(err)
	}

	fr := NewFileReceiver("Test Device", tmp, false)
	if err := fr.Init(); err != nil {
		t.Fatal(err)
	}
	fr.supportHttps = true
	fr.cert = serverCert
	fr.SetListenAddr("127.0.0.1:0")

	var registered []models.Announcement
	fr.newDiscoverer = func() (receiverDiscoverer, error) {
		return &recordingDiscoverer{
			stop: make(chan struct{}),
			onRegister: func(a models.Announcement) {
				registered = append(registered, a)
			},
		}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("receiver failed: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("receiver did not stop")
		}
	})
	select {
	case <-fr.Ready():
	case <-time.After(3 * time.Second):
		t.Fatal("receiver did not become ready")
	}
	addr := fr.ListenAddr()

	withCert := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
			Certificates:       []tls.Certificate{clientCert},
		},
	}}

	// 1. /prepare-upload claiming another device's fingerprint must be rejected with 403.
	spoofedReq := models.PreUploadReq{
		Info: &models.SenderInfo{
			DeviceInfo: models.DeviceInfo{Alias: "Spoofer", Version: "2.2", Fingerprint: "DEADBEEF"},
			Port:       53317,
			Protocol:   "https",
		},
		Files: models.FileMetas{
			"f1": {Id: "f1", Filename: "a.txt", Size: 5, FileMIME: "text/plain"},
		},
	}
	body, _ := json.Marshal(spoofedReq)
	resp, err := withCert.Post(fmt.Sprintf("https://%s/api/localsend/v2/prepare-upload", addr), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("spoofed prepare-upload failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("spoofed prepare-upload status = %d; want 403", resp.StatusCode)
	}

	// 2. /prepare-upload with a lowercase claim matching the client cert must succeed.
	validReq := spoofedReq
	validReq.Info.Fingerprint = strings.ToLower(clientFingerprint)
	body, _ = json.Marshal(validReq)
	resp, err = withCert.Post(fmt.Sprintf("https://%s/api/localsend/v2/prepare-upload", addr), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("matching prepare-upload failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("lowercase matching prepare-upload status = %d; want 200", resp.StatusCode)
	}

	// 3. /register with mismatched fingerprint answers 200 but ignores the peer.
	spoofReg := models.Announcement{
		DeviceInfo: models.DeviceInfo{Alias: "Spoofer", Version: "2.2", Fingerprint: "DEADBEEF"},
		Protocol:   "https",
		Port:       53317,
	}
	body, _ = json.Marshal(spoofReg)
	resp, err = withCert.Post(fmt.Sprintf("https://%s/api/localsend/v2/register", addr), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("spoofed register failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("spoofed register status = %d; want 200", resp.StatusCode)
	}
	if len(registered) != 0 {
		t.Fatalf("spoofed register was recorded in discovery: %#v", registered)
	}

	// 4. /register with matching fingerprint (case-insensitive) is recorded.
	validReg := spoofReg
	validReg.Fingerprint = strings.ToLower(clientFingerprint)
	body, _ = json.Marshal(validReg)
	resp, err = withCert.Post(fmt.Sprintf("https://%s/api/localsend/v2/register", addr), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("matching register failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("matching register status = %d; want 200", resp.StatusCode)
	}
	if len(registered) != 1 || registered[0].Fingerprint != clientFingerprint {
		t.Fatalf("registered peers = %#v; want single entry with %q", registered, clientFingerprint)
	}
}

type recordingDiscoverer struct {
	stop       chan struct{}
	onRegister func(models.Announcement)
}

func (d *recordingDiscoverer) Listen() error {
	<-d.stop
	return nil
}
func (d *recordingDiscoverer) Shutdown() error {
	select {
	case <-d.stop:
	default:
		close(d.stop)
	}
	return nil
}
func (d *recordingDiscoverer) RegisterDevice(a models.Announcement) {
	if d.onRegister != nil {
		d.onRegister(a)
	}
}
func (d *recordingDiscoverer) Scan(context.Context, localsend.ScanOptions) (map[string]models.Announcement, error) {
	return nil, nil
}
func (d *recordingDiscoverer) DiscoveredSince(time.Time) map[string]models.Announcement {
	return nil
}
