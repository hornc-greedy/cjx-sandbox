#!/bin/sh
# cjx writes the session's squid.conf into /etc/cjx.
set -e

exec squid -N -f /etc/cjx/squid.conf
