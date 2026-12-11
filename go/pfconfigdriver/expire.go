package pfconfigdriver

import (
	"context"
	"encoding/json"
	"fmt"
)

// expirePayload builds the pfconfig "expire" query: the same request as
// pfconfig::util::socket_expire, asking for a JSON reply
func expirePayload(namespace string, light bool) string {
	lightVal := 0
	if light {
		lightVal = 1
	}

	j, _ := json.Marshal(struct {
		Encoding  string `json:"encoding"`
		Method    string `json:"method"`
		Namespace string `json:"namespace"`
		Light     int    `json:"light"`
	}{
		Encoding:  "json",
		Method:    "expire",
		Namespace: namespace,
		Light:     lightVal,
	})

	return string(j) + "\n"
}

// expireReplyError checks the reply of pfconfig to an expire: {"status":"OK."}
func expireReplyError(namespace string, reply []byte) error {
	var r struct {
		Status string `json:"status"`
	}

	if err := json.Unmarshal(reply, &r); err != nil {
		return fmt.Errorf("invalid reply from pfconfig while expiring %s: %w", namespace, err)
	}

	if r.Status != "OK." {
		return fmt.Errorf("pfconfig did not expire %s: status %q", namespace, r.Status)
	}

	return nil
}

// ExpireNamespace expires a pfconfig namespace on the local pfconfig, as
// pfconfig::manager->expire does in Perl: a hard expire unless light is set.
// FetchSocket panics when pfconfig cannot be reached, the panic is returned as
// an error.
func ExpireNamespace(ctx context.Context, namespace string, light bool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("unable to expire %s in pfconfig: %v", namespace, r)
		}
	}()

	return expireReplyError(namespace, FetchSocket(ctx, expirePayload(namespace, light)))
}
