package firewall

import (
	"strings"
	"testing"
)

func TestSquidConfig(t *testing.T) {
	cases := []struct {
		name     string
		policy   Policy
		upstream string
		want     []string
		wantNot  []string
	}{
		{
			name:   "the allowlist lets its hosts through",
			policy: Policy{Hosts: []string{"api.anthropic.com"}},
			want: []string{
				"http_port 8080\n", "http_access allow CONNECT SSL_ports allowed_dst",
				"acl session src 10.89.0.0/24\nhttp_access deny !session\n",
			},
		},
		{
			name:    "open lets everything through",
			policy:  Policy{Open: true},
			want:    []string{"http_access deny !session\nhttp_access allow all\n"},
			wantNot: []string{"allowed_dst", "http_access deny all"},
		},
		{
			name:     "an upstream proxy takes over name resolution",
			policy:   Policy{},
			upstream: "proxy.corp:3128",
			want:     []string{"cache_peer proxy.corp parent 3128 0 no-query default", "never_direct"},
			wantNot:  []string{"dns_nameservers"},
		},
		{
			name:    "public resolvers without an upstream",
			policy:  Policy{},
			want:    []string{"dns_nameservers 1.1.1.1 8.8.8.8"},
			wantNot: []string{"cache_peer"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := squidConfig(c.policy, []string{"10.89.0.0/24"}, c.upstream)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("missing %q in:\n%s", w, got)
				}
			}
			for _, w := range c.wantNot {
				if strings.Contains(got, w) {
					t.Errorf("unexpected %q in:\n%s", w, got)
				}
			}
		})
	}
}
