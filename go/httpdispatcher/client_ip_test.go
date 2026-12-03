package httpdispatcher

import "testing"

func TestClientIP(t *testing.T) {
	trusted := trustedProxies("192.0.2.10, 192.0.2.11, 198.51.100.0/24, 2001:db8:1::/48, not-a-network/33", "10.0.0.2", "")

	for _, test := range []struct {
		name         string
		remoteAddr   string
		forwardedFor []string
		expected     string
	}{
		{"local proxy, one hop", "100.64.0.1:51000", []string{"10.0.0.5"}, "10.0.0.5"},
		{"loopback proxy, one hop", "127.0.0.1:51000", []string{"10.0.0.5"}, "10.0.0.5"},
		{"local proxy, two header lines", "100.64.0.1:51000", []string{"10.0.0.99", "10.0.0.5"}, "10.0.0.5"},
		{"local proxy, comma separated", "100.64.0.1:51000", []string{"10.0.0.99, 10.0.0.5"}, "10.0.0.5"},
		{"load balancer hop is skipped", "100.64.0.1:51000", []string{"10.0.0.5", "192.0.2.10"}, "10.0.0.5"},
		{"load balancers hops are skipped", "100.64.0.1:51000", []string{"10.0.0.5, 192.0.2.11, 192.0.2.10"}, "10.0.0.5"},
		{"local proxy without header", "100.64.0.1:51000", nil, "0.0.0.0"},
		{"local proxy with trusted hops only", "100.64.0.1:51000", []string{"127.0.0.1"}, "0.0.0.0"},
		{"untrusted peer, header ignored", "10.0.0.7:51000", []string{"10.0.0.5"}, "10.0.0.7"},
		{"untrusted peer without header", "10.0.0.7:51000", nil, "10.0.0.7"},
		{"remote address without port", "10.0.0.7", []string{"10.0.0.5"}, "10.0.0.7"},
		{"IPv6 local proxy", "[::1]:51000", []string{"2001:db8::5"}, "2001:db8::5"},
		{"IPv6 untrusted peer", "[2001:db8::7]:51000", []string{"2001:db8::5"}, "2001:db8::7"},
		{"network of load balancers as peer", "198.51.100.5:51000", []string{"10.0.0.5"}, "10.0.0.5"},
		{"hops in the network are skipped", "198.51.100.5:51000", []string{"10.0.0.5, 198.51.100.9"}, "10.0.0.5"},
		{"peer outside the network", "198.51.101.5:51000", []string{"10.0.0.5"}, "198.51.101.5"},
		{"IPv6 network of load balancers", "[2001:db8:1::7]:51000", []string{"2001:db8::5, 2001:db8:1::9"}, "2001:db8::5"},
		{"IPv6 peer outside the network", "[2001:db8:2::7]:51000", []string{"2001:db8::5"}, "2001:db8:2::7"},
		{"a host name as hop is not a proxy", "198.51.100.5:51000", []string{"proxy.example.org"}, "proxy.example.org"},
		{"management IP as proxy", "10.0.0.2:51000", []string{"10.0.0.5"}, "10.0.0.5"},
	} {
		if got := clientIP(test.remoteAddr, test.forwardedFor, trusted); got != test.expected {
			t.Errorf("%s: got %q, expected %q", test.name, got, test.expected)
		}
	}
}
