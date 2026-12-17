package cloud

import (
	"context"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// notifyClient returns an Intune client whose SCEP validation service
// answers every call with the given status and body.
func notifyClient(t *testing.T, status int, reply string) *Intune {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return &Intune{
		Client:        srv.Client(),
		AccessToken:   "Bearer test-token",
		TransactionID: "txn-1",
		Endpoint:      &APIEndPoint{Uri: srv.URL},
	}
}

// Intune answers a notification with HTTP 200 and a result code in the
// body (Microsoft's reference client, IntuneScepServiceClient.Post): a
// code other than Success means the notification was not recorded.
func TestNotificationReplies_ReportIntuneResultCode(t *testing.T) {
	cert := &x509.Certificate{SerialNumber: big.NewInt(7), NotAfter: time.Now(), Issuer: pkix.Name{CommonName: "PF CA"}}
	ctx := context.Background()

	ok := notifyClient(t, 200, `{"code":"Success","errorDescription":""}`)
	if err := ok.SuccessReply(ctx, cert, []byte("csr"), ""); err != nil {
		t.Fatalf("SuccessReply on Success: %v", err)
	}
	if err := ok.FailureReply(ctx, cert, []byte("csr"), "boom"); err != nil {
		t.Fatalf("FailureReply on Success: %v", err)
	}

	refused := notifyClient(t, 200, `{"code":"ChallengeExpired","errorDescription":"too late"}`)
	if err := refused.SuccessReply(ctx, cert, []byte("csr"), ""); err == nil || !strings.Contains(err.Error(), "ChallengeExpired") || !strings.Contains(err.Error(), "too late") {
		t.Fatalf("SuccessReply on a refusal: err=%v, want the Intune code and description", err)
	}
	if err := refused.FailureReply(ctx, cert, []byte("csr"), "boom"); err == nil || !strings.Contains(err.Error(), "ChallengeExpired") {
		t.Fatalf("FailureReply on a refusal: err=%v, want the Intune code", err)
	}

	down := notifyClient(t, 503, `unavailable`)
	if err := down.SuccessReply(ctx, cert, []byte("csr"), ""); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("SuccessReply on HTTP 503: err=%v, want the status", err)
	}
}
