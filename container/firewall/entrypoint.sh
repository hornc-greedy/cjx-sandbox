#!/bin/sh
# cjx writes the session's squid.conf into /etc/cjx. The CA, the credential lines
# and the agent's proxy password arrive in the environment. Squid reads them from
# the /run tmpfs.
set -e

umask 077
mkdir -p /run/cjx
if [ -n "${CJX_CA:-}" ]; then
	printf '%s\n' "$CJX_CA" > /run/cjx/ca.pem
	printf '%s' "${CJX_CREDENTIALS:-}" > /run/cjx/credentials.conf
	/usr/lib/squid/security_file_certgen -c -s /run/cjx/ssl_db -M 4MB > /dev/null
fi
if [ -n "${CJX_PROXY_AUTH:-}" ]; then
	printf '%s:%s\n' "${CJX_PROXY_AUTH%%:*}" \
		"$(printf '%s' "${CJX_PROXY_AUTH#*:}" | openssl passwd -apr1 -stdin)" > /run/cjx/passwd
fi
unset CJX_CA CJX_CREDENTIALS CJX_PROXY_AUTH

exec squid -N -f /etc/cjx/squid.conf
