package aaa

import (
	"net/http"
	"testing"
)

func TestIsPublic(t *testing.T) {
	for _, test := range []struct {
		path string
		pass bool
	}{
		{"/api/v1/translation", false},
		{"/api/v1/translation/fr", true},
		{"/api/v1/translations", true},
	} {
		if IsPathPublic(test.path) != test.pass {
			t.Errorf("%s failed public test expected %v", test.path, test.pass)
		}
	}

}

func TestDropIdentityHeaders(t *testing.T) {
	header := http.Header{}
	for _, name := range []string{
		"X-PacketFence-Username", "X-PacketFence-Admin-Roles", "X-PacketFence-Admin-Actions",
		"X-PacketFence-Admin-Token", "X-PacketFence-Plugin-Timestamp", "X-PacketFence-Plugin-Signature",
	} {
		header.Set(name, "forged")
	}
	// not canonical, as a client can send them: net/http keeps the name
	header["x-packetfence-admin-roles"] = []string{"ALL"}
	header["X_PacketFence_Username"] = []string{"admin"}
	header["X-PACKETFENCE-ADMIN_ACTIONS"] = []string{"SYSTEM_READ"}
	// not an identity
	header.Set("X-PacketFence-Server", "10.0.0.1")
	header.Set("Authorization", "Bearer token")

	DropIdentityHeaders(header)

	if len(header) != 2 || header.Get("X-PacketFence-Server") != "10.0.0.1" || header.Get("Authorization") != "Bearer token" {
		t.Errorf("left after DropIdentityHeaders: %v", header)
	}
}
