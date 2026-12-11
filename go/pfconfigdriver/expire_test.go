package pfconfigdriver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExpirePayload(t *testing.T) {
	for _, tt := range []struct {
		light bool
		want  int
	}{
		{false, 0},
		{true, 1},
	} {
		p := expirePayload("config::FloatingDevices", tt.light)
		if !strings.HasSuffix(p, "\n") {
			t.Fatalf("payload %q does not end with a newline", p)
		}

		var got map[string]any
		if err := json.Unmarshal([]byte(p), &got); err != nil {
			t.Fatalf("payload %q is not JSON: %s", p, err)
		}

		if got["method"] != "expire" || got["namespace"] != "config::FloatingDevices" || got["encoding"] != "json" {
			t.Errorf("unexpected payload %v", got)
		}

		if got["light"] != float64(tt.want) {
			t.Errorf("light %v, want %d", got["light"], tt.want)
		}
	}
}

func TestExpireReplyError(t *testing.T) {
	if err := expireReplyError("ns", []byte(`{"status":"OK."}`)); err != nil {
		t.Errorf("OK reply: unexpected error %s", err)
	}

	for _, reply := range []string{`{"status":"failed"}`, `{}`, `not json`, ``} {
		if err := expireReplyError("ns", []byte(reply)); err == nil {
			t.Errorf("reply %q: expected an error", reply)
		}
	}
}
