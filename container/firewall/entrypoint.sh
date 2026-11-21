#!/bin/sh
# cjx writes the session's squid.conf into /etc/cjx. The CA and the credential
# lines arrive in the environment. Squid reads them from the /run tmpfs.
set -e

if [ -n "${CJX_CA:-}" ]; then
	umask 077
	mkdir -p /run/cjx
	printf '%s\n' "$CJX_CA" > /run/cjx/ca.pem
	printf '%s' "${CJX_CREDENTIALS:-}" > /run/cjx/credentials.conf
	/usr/lib/squid/security_file_certgen -c -s /run/cjx/ssl_db -M 4MB > /dev/null
fi
unset CJX_CA CJX_CREDENTIALS

exec squid -N -f /etc/cjx/squid.conf
