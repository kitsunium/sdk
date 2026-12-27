package consumer_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/net/server"
	"github.com/kitsunium/sdk/pkg/v1/net/tlsid"
)

func TestPeerAdmission(t *testing.T) {
	a := server.NewAdmission(server.AdmissionConfig{PerAddress: 1, Reserved: 2})
	peer := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
	giveBack, ok := a.Admit(peer)
	if !ok {
		t.Fatal("first peer refused")
	}
	peer.Port++
	if _, ok := a.Admit(peer); ok || a.Refused() != 1 {
		t.Fatal("changing the port bypassed the address budget")
	}
	giveBack()
	giveBack()
	a.SetReserved([]string{peer.String()})
	one, ok := a.Admit(peer)
	if !ok {
		t.Fatal("first reserved slot refused")
	}
	defer one()
	two, ok := a.Admit(peer)
	if !ok {
		t.Fatal("second reserved slot refused")
	}
	defer two()
	if _, ok := a.Admit(peer); ok {
		t.Fatal("reserved budget exceeded")
	}
	// The same budget is available to an SDK-managed listener.
	s := newStream(local, server.PreHandshake(a))
	before := a.Refused()
	c := dial(t, "tcp", bind(t, s))
	var b [1]byte
	if _, err := c.Read(b[:]); err == nil || a.Refused() != before+1 {
		t.Fatalf("shared admission did not refuse the connection: %v", err)
	}
	drain(t, s)
}

// Generate isolated material in memory. The test uses no external CA files.
func peerCredentials(t *testing.T) (*tlsid.PeerCredentials, *x509.Certificate) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	cert := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	source := func() (*tls.Certificate, error) { return cert, nil }
	if _, err := tlsid.NewPeerCredentials(source, nil); !errors.Is(err, tlsid.MaterialInvalid) {
		t.Fatalf("nil roots: %v", err)
	}
	id, err := tlsid.NewPeerCredentials(source, roots)
	if err != nil {
		t.Fatal(err)
	}
	return id, leaf
}

func TestPeerCredentials(t *testing.T) {
	id, leaf := peerCredentials(t)
	if fmt.Sprint(id) != "<redacted>" || fmt.Sprintf("%#v", id) != "<redacted>" {
		t.Fatal("peer credentials not redacted")
	}
	if _, ok := tlsid.PeerOf(tls.ConnectionState{}); ok {
		t.Fatal("unauthenticated peer")
	}
	var verify tlsid.Verify = func(peer tlsid.PeerIdentity) error {
		if !peer.Leaf.Equal(leaf) || len(peer.Chain) == 0 {
			return errors.New("unexpected peer")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	srv := tls.Server(left, id.ServerConfig(verify))
	client := tls.Client(right, id.ClientConfig(verify))
	result := make(chan error, 1)
	go func() { result <- srv.HandshakeContext(ctx) }()
	if err := client.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	for _, c := range []*tls.Conn{client, srv} {
		peer, ok := tlsid.PeerOf(c.ConnectionState())
		if !ok || !peer.Leaf.Equal(leaf) || peer.SPKI == [32]byte{} {
			t.Fatal("missing peer after mutual TLS")
		}
	}
	refused := errors.New("wrong cluster")
	cfg := id.ClientConfig(func(tlsid.PeerIdentity) error { return refused })
	if err := cfg.VerifyConnection(client.ConnectionState()); !errors.Is(err, refused) {
		t.Fatalf("peer policy not enforced: %v", err)
	}
}
