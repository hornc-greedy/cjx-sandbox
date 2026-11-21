package firewall

import (
	"fmt"
	"net"
	"strings"
)

// A Policy is what one session's Squid lets through.
type Policy struct {
	Hosts []string // the allowlist, unless Open
	Open  bool     // any host on any port, for --no-firewall
}

// Paths inside the firewall container. /etc/cjx is the session directory.
const allowlistInContainer = "/etc/cjx/allowlist"

// squidConfig is the session's squid.conf. subnets are the session network's,
// the only clients Squid serves; upstream is a host:port parent proxy, or "".
func squidConfig(p Policy, subnets []string, upstream string) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("# Written by cjx for one session.")
	line("http_port 8080")

	line("")
	line("acl session src %s", strings.Join(subnets, " "))
	line("http_access deny !session")
	if p.Open {
		line("http_access allow all")
	} else {
		// -n: no reverse DNS, so an IP destination never matches.
		line(`acl allowed_dst dstdomain -n "%s"`, allowlistInContainer)
		line("acl SSL_ports port 443")
		line("acl CONNECT method CONNECT")
		line("http_access allow CONNECT SSL_ports allowed_dst")
		line("http_access deny all")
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
		// A corporate network usually blocks public resolvers; its proxy resolves.
		host, port, _ := net.SplitHostPort(upstream)
		line("cache_peer %s parent %s 0 no-query default", host, port)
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
