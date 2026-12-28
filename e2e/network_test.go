package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// network stands between Syncline and the internet. Go programs send their HTTPS
// connections to the proxy in $HTTPS_PROXY, and trust the certificates in
// $SSL_CERT_FILE. That way the real program, unchanged, talks to the fake
// OneDrive, and nothing can reach the real one.
type network struct {
	proxy    *httptest.Server
	certFile string

	mu      sync.Mutex
	offline bool
	conns   map[net.Conn]bool
}

func newNetwork(t *testing.T, drive *oneDrive) *network {
	t.Helper()
	hosts := []string{graphHost, loginHost, downloadHost, uploadHost}
	cert, certPEM := newCertificate(t, hosts)

	server := httptest.NewUnstartedServer(drive)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	t.Cleanup(server.Close)

	n := &network{certFile: filepath.Join(t.TempDir(), "cert.pem"), conns: map[net.Conn]bool{}}
	if err := os.WriteFile(n.certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	n.proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if r.Method != http.MethodConnect || !slices.Contains(hosts, host) {
			t.Errorf("Syncline tried to reach %s %s", r.Method, r.Host)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		n.connect(w, server.Listener.Addr().String())
	}))
	t.Cleanup(n.proxy.Close)
	t.Cleanup(func() { n.setOffline(true) }) // first, or Close would wait for them
	return n
}

// env returns the variables that make a program use the network.
func (n *network) env() []string {
	return []string{
		"HTTPS_PROXY=" + n.proxy.URL,
		"SSL_CERT_FILE=" + n.certFile,
		"SSL_CERT_DIR=" + filepath.Dir(n.certFile),
	}
}

// setOffline cuts every connection and refuses new ones, or allows them again.
func (n *network) setOffline(offline bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.offline = offline
	if offline {
		for c := range n.conns {
			_ = c.Close()
		}
		clear(n.conns)
	}
}

// track remembers the connections, to cut them later. It returns false if the
// network is offline.
func (n *network) track(conns ...net.Conn) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.offline {
		return false
	}
	for _, c := range conns {
		n.conns[c] = true
	}
	return true
}

// connect joins the client of a CONNECT request to the server at addr.
func (n *network) connect(w http.ResponseWriter, addr string) {
	server, err := net.Dial("tcp", addr)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer func() { _ = server.Close() }()
	if !n.track(server) {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	client, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	if !n.track(client) {
		return
	}
	if _, err := io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		done <- struct{}{}
	}
	go pipe(server, client)
	go pipe(client, server)
	<-done // the deferred Close calls end the other one
}

// newCertificate returns a certificate for hosts that vouches for itself.
func newCertificate(t *testing.T, hosts []string) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "Syncline tests"},
		DNSNames:     hosts,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	return cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
