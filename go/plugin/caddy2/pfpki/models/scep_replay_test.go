package models_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"testing"

	"github.com/inverse-inc/packetfence/go/plugin/caddy2/pfpki/certutils"
	"github.com/inverse-inc/packetfence/go/plugin/caddy2/pfpki/internal/testutil"
	"github.com/inverse-inc/packetfence/go/plugin/caddy2/pfpki/models"
	"github.com/inverse-inc/scep/scep"
	scepserver "github.com/inverse-inc/scep/server"
)

// TestSCEPReplayMiddleware covers a SCEP client that sends its request
// again (a retransmission after a timeout, or an MDM retry loop): the
// same key asking for the same CN must get the certificate it was
// already issued, not a new one. On a profile that allows unlimited
// certificates per CN nothing else stops a new certificate per request.
func TestSCEPReplayMiddleware(t *testing.T) {
	env := testutil.NewEnv(t)
	caRow := mustCreateCA(t, env, "replay-ca", certutils.KEY_RSA, 2048, x509.SHA256WithRSA)
	p := profileTemplate("replay-prof", caRow, certutils.KEY_RSA, 2048, x509.SHA256WithRSA)
	p.AllowDuplicatedCN = 1
	p.DB, p.Ctx = env.DB, env.Ctx
	pinfo, err := p.New()
	if err != nil {
		t.Fatalf("Profile.New: %v", err)
	}
	prof := pinfo.Entries.([]models.Profile)[0]

	leaf := models.Cert{DB: env.DB, Ctx: env.Ctx, Cn: "device-1", Mail: "dev@example.test", ProfileID: prof.ID}
	if _, err := leaf.New(); err != nil {
		t.Fatalf("Cert.New: %v", err)
	}
	var row models.Cert
	if err := env.DB.Where("cn = ?", "device-1").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(row.Cert))
	issued, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	depot := models.CA{DB: env.DB, Ctx: env.Ctx}
	request := func(cn string, pub crypto.PublicKey) *scep.CSRReqMessage {
		return &scep.CSRReqMessage{CSR: &x509.CertificateRequest{Subject: pkix.Name{CommonName: cn}, PublicKey: pub}}
	}
	fresh := &x509.Certificate{}
	run := func(renewalDays int, m *scep.CSRReqMessage) (*x509.Certificate, int) {
		signed := 0
		next := scepserver.CSRSignerFunc(func(*scep.CSRReqMessage) (*x509.Certificate, error) {
			signed++
			return fresh, nil
		})
		crt, err := models.SCEPReplayMiddleware(depot, prof.Name, renewalDays, next).SignCSR(m)
		if err != nil {
			t.Fatalf("SignCSR: %v", err)
		}
		return crt, signed
	}

	// Same key, same CN: the certificate already issued, nothing signed.
	if crt, signed := run(14, request("device-1", issued.PublicKey)); signed != 0 || !crt.Equal(issued) {
		t.Fatalf("replay: signed=%d, same certificate=%v", signed, crt.Equal(issued))
	}
	// Another key is a new enrollment or a renewal.
	if crt, signed := run(14, request("device-1", &otherKey.PublicKey)); signed != 1 || crt != fresh {
		t.Fatalf("new key: signed=%d", signed)
	}
	// Another CN with the same key is not this certificate.
	if _, signed := run(14, request("device-2", issued.PublicKey)); signed != 1 {
		t.Fatalf("other CN: signed=%d", signed)
	}
	// Inside the renewal window the same key is a renewal: sign.
	if _, signed := run(100000, request("device-1", issued.PublicKey)); signed != 1 {
		t.Fatalf("renewal window: signed=%d", signed)
	}
}
