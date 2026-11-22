package firewall

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
)

// A Policy is what one session's Squid lets through.
type Policy struct {
	Hosts      []string // the allowlist, unless Open
	Open       bool     // any host on any port, for --no-firewall
	Secrets    []Secret // credentials to add on the way to their hosts
	LocalPorts []int    // model servers on the user's loopback
}

// clients says who may use a session's Squid.
type clients struct {
	subnets []string // the session network's, empty when Squid listens on loopback
	// model server ports Squid passes on to the host of a podman machine
	machinePorts []int
}

// A Secret is a credential with the value the firewall puts into its header.
type Secret struct {
	config.Credential
	Value string
}

// Paths inside the firewall container. /etc/cjx is the session directory,
// /run/cjx a tmpfs the entrypoint fills from the environment.
const (
	allowlistInContainer   = "/etc/cjx/allowlist"
	caInContainer          = "/run/cjx/ca.pem"
	certDBInContainer      = "/run/cjx/ssl_db"
	credentialsInContainer = "/run/cjx/credentials.conf"
	passwordsInContainer   = "/run/cjx/passwd"
)

// machineHost is the name a podman machine's containers reach the user's
// loopback by.
const machineHost = "host.containers.internal"

// squidConfig returns the session's squid.conf, which holds no secret. c says
// which clients Squid serves. upstream is a host:port parent proxy, or "".
func squidConfig(p Policy, c clients, upstream string) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("# Written by cjx for one session.")
	if len(p.Secrets) == 0 {
		line("http_port 8080")
	} else {
		line("http_port 8080 ssl-bump tls-cert=%s", caInContainer)
		line("sslcrtd_program /usr/lib/squid/security_file_certgen -s %s -M 4MB",
			certDBInContainer)
		// The helpers count against the container's PID limit.
		line("sslcrtd_children 4 startup=1 idle=1")
	}

	line("")
	if len(c.subnets) > 0 {
		line("acl session src %s", strings.Join(c.subnets, " "))
	} else {
		// On loopback every local process could connect, so the agent signs in.
		line("auth_param basic program /usr/lib/squid/basic_ncsa_auth %s", passwordsInContainer)
		line("auth_param basic realm cjx")
		line("acl session proxy_auth REQUIRED")
	}
	line("acl https proto HTTPS")
	for _, port := range c.machinePorts {
		// The agent reaches the model server here as if it were its own loopback.
		line("http_port %d accel defaultsite=%s name=model%d", port, machineHost, port)
		line("cache_peer %s parent %d 0 no-query originserver name=model%d",
			machineHost, port, port)
		line("acl to_model%d myportname model%d", port, port)
		line("cache_peer_access model%d allow to_model%d", port, port)
		line("cache_peer_access model%d deny all", port)
		line("http_access allow to_model%d", port)
	}
	line("http_access deny !session")
	if len(p.Secrets) > 0 {
		// The firewall sees inside the tunnels it opens to add a credential,
		// and a git push there would carry the user's credential. Both marks
		// of the request that writes come from Git's HTTP protocol.
		line(`acl git_push_path urlpath_regex /git-receive-pack$`)
		line(`acl git_push_type req_header Content-Type -i ^application/x-git-receive-pack-request`)
		line("http_access deny https git_push_path")
		line("http_access deny https git_push_type")
	}
	if p.Open {
		line("http_access allow all")
	} else {
		// -n skips reverse DNS, so an IP destination never matches.
		line(`acl allowed_dst dstdomain -n "%s"`, allowlistInContainer)
		line("acl SSL_ports port 443")
		line("acl CONNECT method CONNECT")
		line("http_access allow CONNECT SSL_ports allowed_dst")
		if len(p.Secrets) > 0 {
			// The requests inside a tunnel the firewall opens to add a credential.
			line("http_access allow https SSL_ports allowed_dst")
		}
		line("http_access deny all")
	}

	if len(p.Secrets) > 0 {
		// A tunnel is opened only when both the CONNECT target and the TLS
		// server name are a credential host. Every other one passes untouched, with
		// the server's own certificate.
		hosts := strings.Join(squidEntries(secretHosts(p.Secrets)), " ")
		line("")
		line("acl step1 at_step SslBump1")
		line("acl credential_connect dstdomain -n %s", hosts)
		line("acl credential_tls ssl::server_name %s", hosts)
		line("ssl_bump splice !credential_connect")
		line("ssl_bump peek step1")
		line("ssl_bump bump credential_tls")
		line("ssl_bump splice all")
		for i, s := range p.Secrets {
			line("acl credential_%d dstdomain -n %s", i, strings.Join(squidEntries(s.Hosts), " "))
			// Only requests inside a TLS tunnel, so neither plain HTTP nor the
			// CONNECT to a parent proxy ever carries the value.
			line("request_header_access %s deny https credential_%d", s.Header, i)
		}
		line("include %s", credentialsInContainer)
	}

	line("")
	line("cache deny all")
	line("access_log stdio:/dev/stdout combined")
	line("cache_log /dev/stdout")
	line("logfile_rotate 0")
	if upstream == "" {
		// Public resolvers, so the firewall works whatever the host's DNS is.
		line("dns_nameservers 1.1.1.1 8.8.8.8")
	} else {
		// A corporate network usually blocks public resolvers, but its proxy resolves.
		host, port, _ := net.SplitHostPort(upstream)
		line("cache_peer %s parent %s 0 no-query default name=upstream", host, port)
		for _, port := range c.machinePorts {
			line("cache_peer_access upstream deny to_model%d", port)
		}
		line("never_direct allow all")
	}
	line("forwarded_for delete")
	line("pid_filename none")
	line("shutdown_lifetime 1 second")
	line("pipeline_prefetch off")
	// CAP_NET_RAW is dropped, so the ICMP pinger would spin on retries.
	line("pinger_enable off")
	return b.String()
}

// credentialLines returns the secret half of the configuration. It adds one
// header per credential, only on the way to that credential's hosts.
func credentialLines(secrets []Secret) string {
	var b strings.Builder
	for i, s := range secrets {
		fmt.Fprintf(&b, "request_header_add %s \"%s\" https credential_%d\n",
			s.Header, fmt.Sprintf(s.Format, s.Value), i)
	}
	return b.String()
}

func squidEntries(hosts []string) []string {
	entries := make([]string, 0, len(hosts))
	for _, h := range hosts {
		entries = append(entries, squidEntry(h))
	}
	return entries
}

// secretHosts is every host a credential goes to, once each.
func secretHosts(secrets []Secret) []string {
	var hosts []string
	for _, s := range secrets {
		for _, h := range s.Hosts {
			if !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
	}
	return hosts
}
