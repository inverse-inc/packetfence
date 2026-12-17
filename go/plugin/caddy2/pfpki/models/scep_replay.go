package models

import (
	"crypto"
	"crypto/x509"
	"fmt"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/scep/scep"
	scepserver "github.com/inverse-inc/scep/server"
)

// scepReplayLookback bounds how many certificates of one CN are parsed
// to find the one a replayed request already got, newest first.
const scepReplayLookback = 50

// SCEPReplayMiddleware answers a SCEP request that was already served
// with the certificate it got, instead of signing a new one. A client
// that did not get the answer in time sends the same request again,
// and an MDM retries a profile it could not install: with the same key
// and the same CN, that is the same certificate. Without this, every
// repeat is a new certificate on a profile that allows several per CN.
//
// A request with another key is a new enrollment or a renewal and goes
// to next, and so does the same key once its certificate is inside the
// renewal window (renewalDays before it expires). It wraps the signer
// itself, inside the challenge and cloud verification: a replay is
// verified like any other request before it gets an answer.
func SCEPReplayMiddleware(depot CA, profile string, renewalDays int, next scepserver.CSRSigner) scepserver.CSRSignerFunc {
	return func(m *scep.CSRReqMessage) (*x509.Certificate, error) {
		cn := m.CSR.Subject.CommonName
		if crt := depot.issuedCertForKey(profile, cn, m.CSR.PublicKey, renewalDays); crt != nil {
			log.LoggerWContext(depot.Ctx).Info(fmt.Sprintf(
				"SCEP: repeated request for CN %q under profile %q, answering with the certificate already issued (serial %s)",
				cn, profile, crt.SerialNumber))
			return crt, nil
		}
		return next.SignCSR(m)
	}
}

// issuedCertForKey returns the live certificate issued under profile
// for cn and this public key, or nil when there is none or it is due
// for renewal. Revoked certificates are not in the certificate table.
func (c CA) issuedCertForKey(profile, cn string, pub crypto.PublicKey, renewalDays int) *x509.Certificate {
	key, ok := pub.(interface{ Equal(crypto.PublicKey) bool })
	if !ok || cn == "" {
		return nil
	}
	var certs []Cert
	if err := c.DB.Where("cn = ? AND profile_name = ?", cn, profile).Order("id DESC").Limit(scepReplayLookback).Find(&certs).Error; err != nil {
		return nil
	}
	renewFrom := time.Now().Add(time.Duration(renewalDays) * 24 * time.Hour)
	for _, row := range certs {
		crt, err := parseCertPEM(row.Cert)
		if err != nil || !key.Equal(crt.PublicKey) {
			continue
		}
		if !crt.NotAfter.After(renewFrom) {
			return nil
		}
		return crt
	}
	return nil
}
