package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Only a hospital that shows its certificate may speak on the open network.
func TestSocketWithCertificates(t *testing.T) {
	dir := t.TempDir()
	issue := func(name string) tls.Certificate {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		c := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
		der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
		if err != nil {
			t.Fatal(err)
		}
		kb, _ := x509.MarshalPKCS8PrivateKey(k)
		cp, kp := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})
		os.WriteFile(filepath.Join(dir, name+".pem"), cp, 0o600) //nolint:errcheck // the load fails
		os.WriteFile(filepath.Join(dir, name+".key"), kp, 0o600) //nolint:errcheck // the load fails
		p, err := tls.X509KeyPair(cp, kp)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	issue("us")
	known, stranger := issue("hospital"), issue("stranger")
	t.Setenv("HL7_CERT", filepath.Join(dir, "us.pem"))
	t.Setenv("HL7_CERT_KEY", filepath.Join(dir, "us.key"))
	t.Setenv("HL7_CLIENTS", filepath.Join(dir, "hospital.pem"))
	l, err := socket("0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { c.Write([]byte("hi")); c.Close() }() //nolint:errcheck // the other side sees it
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	try := func(certs ...tls.Certificate) error {
		c, err := tls.Dial("tcp", "127.0.0.1:"+port, &tls.Config{InsecureSkipVerify: true, Certificates: certs}) //nolint:gosec // the server's side is what is tried
		if err != nil {
			return err
		}
		defer c.Close()
		_, err = c.Read(make([]byte, 2))
		return err
	}
	if err := try(known); err != nil {
		t.Error("the hospital was turned away:", err)
	}
	if try() == nil {
		t.Error("somebody without a certificate came in")
	}
	if try(stranger) == nil {
		t.Error("a stranger's certificate was taken")
	}
}
