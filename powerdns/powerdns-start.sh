#!/bin/sh
set -eu

state=/var/lib/powerdns
if [ ! -f "$state/.cdn-test-initialized" ]; then
  if [ ! -s "$state/pdns.sqlite3" ]; then
    sqlite3 "$state/pdns.sqlite3" < /usr/local/share/doc/pdns/schema.sqlite3.sql
  fi
  if ! pdnsutil zone list cdn.test >/dev/null 2>&1; then
    pdnsutil zone create cdn.test ns1.cdn.test.
  fi
  pdnsutil rrset replace cdn.test cdn.test. SOA 60 'ns1.cdn.test. hostmaster.cdn.test. 1 3600 600 86400 60'
  pdnsutil rrset replace cdn.test cdn.test. NS 60 ns1.cdn.test.
  pdnsutil rrset replace cdn.test ns1.cdn.test. A 60 127.0.0.1
  pdnsutil rrset replace cdn.test sample.cdn.test. A 60 192.0.2.10
  pdnsutil metadata set cdn.test SOA-EDIT-API INCREASE
  touch "$state/.cdn-test-initialized"
fi

exec /usr/local/sbin/pdns_server-startup \
  --webserver-address=0.0.0.0 --webserver-allow-from=127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16 \
  --disable-axfr=yes --dnsupdate=no
