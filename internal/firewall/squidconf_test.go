package firewall

import (
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
)

func secret(name string, hosts []string, header, format, value string) Secret {
	return Secret{Credential: config.Credential{
		Name: name, Hosts: hosts, Header: header, Format: format,
	}, Value: value}
}

func TestSquidConfig(t *testing.T) {
	claude := secret("claude", []string{"api.anthropic.com"}, "Authorization", "Bearer %s", "tok")
	gh := secret("gh", []string{"api.github.com", "uploads.github.com"},
		"Authorization", "token %s", "ghp")
	cases := []struct {
		name     string
		policy   Policy
		upstream string
		want     []string
		wantNot  []string
	}{
		{
			name:   "allowlist without credentials opens no tunnel",
			policy: Policy{Hosts: []string{"api.anthropic.com"}},
			want: []string{
				"http_port 8080\n", "http_access allow CONNECT SSL_ports allowed_dst",
				"acl session src 10.89.0.0/24\nacl https proto HTTPS\nhttp_access deny !session\n",
			},
			wantNot: []string{
				"ssl-bump", "ssl_bump", "request_header", "include", "allow https", "git_push",
			},
		},
		{
			name:   "open lets everything through",
			policy: Policy{Open: true},
			want:   []string{"http_access deny !session\nhttp_access allow all\n"},
			wantNot: []string{
				"allowed_dst", "http_access deny all", "ssl-bump",
			},
		},
		{
			name:   "credentials open only their hosts",
			policy: Policy{Secrets: []Secret{claude, gh}},
			want: []string{
				"http_port 8080 ssl-bump tls-cert=/run/cjx/ca.pem\n",
				"acl credential_connect dstdomain -n api.anthropic.com api.github.com" +
					" uploads.github.com\n",
				"acl credential_tls ssl::server_name api.anthropic.com api.github.com" +
					" uploads.github.com\n",
				"ssl_bump splice !credential_connect\nssl_bump peek step1\n" +
					"ssl_bump bump credential_tls\nssl_bump splice all\n",
				"acl credential_0 dstdomain -n api.anthropic.com\n",
				"request_header_access Authorization deny https credential_0\n",
				"acl credential_1 dstdomain -n api.github.com uploads.github.com\n",
				"request_header_access Authorization deny https credential_1\n",
				"include /run/cjx/credentials.conf\n",
				"http_access allow https SSL_ports allowed_dst",
			},
			wantNot: []string{"tok", "ghp"},
		},
		{
			// Squid reads http_access top down, so the refusal has to come
			// before the open policy lets everything through.
			name:   "a git push to a credential host is refused, also when open",
			policy: Policy{Open: true, Secrets: []Secret{gh}},
			want: []string{
				"http_access deny !session\n" +
					"acl git_push_path urlpath_regex /git-receive-pack$\n" +
					"acl git_push_type req_header Content-Type -i ^application/x-git-receive-pack-request\n" +
					"http_access deny https git_push_path\nhttp_access deny https git_push_type\n" +
					"http_access allow all\n",
			},
		},
		{
			name: "a wildcard host covers its subdomains",
			policy: Policy{Secrets: []Secret{
				secret("netrc", []string{"*.review.example.com"}, "Authorization", "Basic %s", "x"),
			}},
			want: []string{
				"acl credential_tls ssl::server_name .review.example.com\n",
				"acl credential_0 dstdomain -n .review.example.com\n",
			},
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
			got := squidConfig(c.policy, clients{subnets: []string{"10.89.0.0/24"}}, c.upstream)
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

// On loopback the agent signs in, and in a podman machine Squid passes each
// model port on to the host, never through a corporate parent.
func TestSquidConfigOnLoopback(t *testing.T) {
	got := squidConfig(Policy{}, clients{machinePorts: []int{11434}}, "proxy.corp:3128")
	for _, w := range []string{
		"auth_param basic program /usr/lib/squid/basic_ncsa_auth /run/cjx/passwd\n",
		"acl session proxy_auth REQUIRED\n",
		"http_port 11434 accel defaultsite=host.containers.internal name=model11434\n",
		"cache_peer host.containers.internal parent 11434 0 no-query originserver name=model11434\n",
		"http_access allow to_model11434\nhttp_access deny !session\n",
		"cache_peer_access upstream deny to_model11434\n",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "acl session src") {
		t.Errorf("a loopback Squid filters by source:\n%s", got)
	}
}

// Each credential gets its own header, and only on the way to its own hosts:
// two Authorization headers on different hosts must not overwrite each other.
func TestCredentialLines(t *testing.T) {
	got := credentialLines([]Secret{
		secret("claude", []string{"api.anthropic.com"}, "Authorization", "Bearer %s", "tok"),
		secret("key", []string{"api.openai.com"}, "x-api-key", "%s", "sk"),
	})
	want := "request_header_add Authorization \"Bearer tok\" https credential_0\n" +
		"request_header_add x-api-key \"sk\" https credential_1\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
