//go:build integration

package k8s

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

type backdatedAuthn struct {
	caPEM      []byte
	caKey      *ecdsa.PrivateKey
	caCert     *x509.Certificate
	caCrtPath  string
	serverCert []byte
	serverKey  []byte
}

func newBackdatedAuthn(t *testing.T) (*backdatedAuthn, string) {
	t.Helper()
	caKey, caCert, caPEM, caKeyPEM := newCertificateAuthority(t)
	serverCert, serverKey, err := signCertificate(caCert, caKey, certificateTemplate{
		commonName: "localhost", serial: 2, usages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		dnsNames: []string{"localhost"}, ipAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	})
	if err != nil {
		t.Fatal(err)
	}
	authn := &backdatedAuthn{caPEM: caPEM, caKey: caKey, caCert: caCert, serverCert: serverCert, serverKey: serverKey}
	dir := t.TempDir()
	for name, data := range map[string][]byte{
		"apiserver.crt": serverCert, "apiserver.key": serverKey,
		"ca.crt": caPEM, "sa-signer.crt": caPEM, "sa-signer.key": caKeyPEM,
	} {
		mode := os.FileMode(0o640)
		if name == "apiserver.key" || name == "sa-signer.key" {
			mode = 0o600
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	return authn, dir
}

func (a *backdatedAuthn) Configure(workDir string, args *envtest.Arguments) error {
	a.caCrtPath = filepath.Join(workDir, "client-cert-auth-ca.crt")
	args.Set("client-ca-file", a.caCrtPath)
	return nil
}

func (a *backdatedAuthn) Start() error {
	if a.caCrtPath == "" {
		return fmt.Errorf("start called before configure")
	}
	return os.WriteFile(a.caCrtPath, a.caPEM, 0o640)
}

func (a *backdatedAuthn) AddUser(user envtest.User, baseCfg *rest.Config) (*rest.Config, error) {
	cert, key, err := signCertificate(a.caCert, a.caKey, certificateTemplate{
		commonName: user.Name, serial: time.Now().UnixNano(), organization: user.Groups,
		usages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		return nil, err
	}
	cfg := rest.CopyConfig(baseCfg)
	cfg.CertData = cert
	cfg.KeyData = key
	cfg.CAData = a.caPEM
	return cfg, nil
}

func (a *backdatedAuthn) Stop() error { return nil }

type certificateTemplate struct {
	commonName   string
	organization []string
	serial       int64
	usages       []x509.ExtKeyUsage
	dnsNames     []string
	ipAddresses  []net.IP
}

func newCertificateAuthority(t *testing.T) (*ecdsa.PrivateKey, *x509.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "aegis-envtest"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyPEM})
}

func signCertificate(ca *x509.Certificate, caKey *ecdsa.PrivateKey, spec certificateTemplate) ([]byte, []byte, error) {
	if len(spec.usages) == 0 {
		return nil, nil, fmt.Errorf("certificate usages required")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(spec.serial), Subject: pkix.Name{CommonName: spec.commonName, Organization: spec.organization},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: spec.usages,
		DNSNames: spec.dnsNames, IPAddresses: spec.ipAddresses,
	}
	if spec.usages[0] == x509.ExtKeyUsageServerAuth {
		template.KeyUsage |= x509.KeyUsageKeyEncipherment
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, key.Public(), caKey)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyPEM}), nil
}
