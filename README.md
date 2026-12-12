# GO CDN STACK

This project implements a **Content Delivery Network (CDN)** system with the following stack:

- **Gin** (HTTP framework)
- **React + Tailwind CSS** (administration dashboard)
- **MongoDB** (Control Panel persistence)
- **NATS** (messaging bus for events & health checks)
- **Prometheus** (edge metrics collection and storage)
- **Monorepo** structure with multiple services

## 📂 Repository Structure

```
.
├── dashboard           # React administration dashboard
├── control-panel       # Management API + MongoDB persistence + NATS subscriber
├── edge                # Edge CDN service (serves cached content, proxies requests)
└── origin-sample       # Sample origin server (static files for testing)
```

### Service Breakdown

#### **Dashboard**
- Modern administration interface for user lifecycle and credentials, CDN configurations, and edge-node health
- Uses a same-origin reverse proxy to access the control-panel API
- Available at `http://localhost:3000` when running with Docker Compose

#### **Control Panel**
- REST API to manage users, CDNs, and snapshots
- Persists data in MongoDB
- Publishes configuration-change notifications and subscribes to edge health via NATS

#### **Edge**
- Receives client requests
- Caches static content (images, CSS, JS, fonts, video, audio)
- Proxies cache misses and non-cacheable requests directly to origin servers
- Stores cache on disk
- Loads a last-known-good configuration snapshot from disk at startup
- Synchronizes configuration at startup, periodically, and after NATS events
- Publishes health status directly through NATS

#### **Origin Sample**
- Simple static file server (images, JSON, video) for testing CDN flows

---

## 🚀 How to Run

### Docker Compose

The complete local stack runs without a `.env` file:

```bash
docker compose up -d --build --wait
```

Open the dashboard at [http://localhost:3000](http://localhost:3000). The
dashboard proxies API requests to the control-panel container, so no separate
browser-side API configuration is required. Create the first dashboard account
with the interactive command:

```bash
docker compose exec control-panel ./app create-user --email admin@example.test
```

The edge serves HTTP on port 8080 by default. PowerDNS initializes `cdn.test`
and serves authoritative DNS on loopback port 1053. MongoDB, NATS, and the
PowerDNS management API are reachable from their Compose networks.

Prometheus is available at [http://localhost:9090](http://localhost:9090). It
scrapes the edge metrics endpoint every 15 seconds and retains data for 30 days
in the persistent `prometheus_data` Docker volume.

Prometheus discovers edge nodes from `prometheus/targets/edge.json`. Add a target
with its display name to that file and Prometheus will load it within 30 seconds
without a restart:

```json
{
  "targets": ["edge-02:8090"],
  "labels": { "edge_node": "edge-02" }
}
```

Keep each target reachable from the Prometheus container. The Grafana dashboard
builds its **Edge Node** filter automatically from these labels.

Grafana is available at [http://localhost:3001](http://localhost:3001). Sign in
as `admin` using `GRAFANA_ADMIN_PASSWORD` (`admin` by default for local
development). The provisioned **CDN Edge Overview** dashboard visualizes traffic,
latency, cache efficiency, throughput, origin performance, storage, and errors.

Docker Compose uses development-only credentials by default. For a shared or
production deployment, set strong, different `JWT_SECRET` and `EDGE_SERVICE_TOKEN`
values in the environment, or copy the root `.env.example` to `.env` and replace
both values before starting the stack.

### Local authoritative DNS

The default stack includes PowerDNS and its test zone. After running
`docker compose up -d --build --wait`, query it directly:

```bash
dig @127.0.0.1 -p 1053 cdn.test SOA +norecurse
dig @127.0.0.1 -p 1053 sample.cdn.test A +tcp +norecurse
```

In the dashboard at `http://127.0.0.1:3000`, open **Domains**. The existing
`cdn.test` zone is listed with its current records. **Add domain** creates
another authoritative PowerDNS zone. Each domain has its own records, draft,
published revision, and previous revision for rollback. PowerDNS serves the
published records from its SQLite volume and exposes its management API on the
private Compose network.

Set `DNS_MANAGED_NAMESERVERS` to a comma-separated list of authoritative
nameserver hostnames before creating public zones, for example
`ns1.dns-provider.net,ns2.dns-provider.net`. These hostnames must be outside
the zones you add and must resolve publicly to infrastructure serving those
zones. The local default is `ns1.cdn.test`. For an existing domain, recreate
its records and check the new authoritative answers before changing
nameservers at the registrar. Public certificate issuance needs delegation
to these nameservers. Keep a single control-panel instance handling DNS writes
and reconciliation.

On an `A` record, select **Enable proxy**, enter the origin URL and cache TTL,
and choose **Save and enable proxy**. Cache TTL zero disables caching. When
there are other drafts, save the record and select **Publish revision** to
publish them together. The panel prepares the CDN route and requests a
certificate, retaining the served revision until an Edge is ready. Turning off
Proxy restores the DNS-only addresses after publication. The existing CDN route
can be retired in **CDN Management** after the previous DNS TTL has elapsed. DNS-only
records support `A`, `AAAA`, `CNAME`, `TXT`, and `MX`. Remove a matching
`AAAA` record before proxying an `A` record so IPv6 traffic cannot bypass
the Edge.

Open a domain and choose **Delete domain** to remove its PowerDNS zone and DNS
revisions. Confirming deletion starts it immediately, even when the registrar
still delegates to this server. The panel retries interrupted deletions.
Standalone CDN configurations can be removed separately in **CDN Management**.

To retire a route, publish its DNS removal or replacement first. The control
panel blocks route retirement while a published or pending proxied record
references it and until the previously served TTLs have elapsed.

### Managed certificate setup

To retain an existing pre-provisioned primary zone, keep its `DNS_ZONE_NAME`,
`DNS_ZONE_NAMESERVER`, `DNS_ZONE_NAMESERVER_ADDRESS`, and `DNS_ZONE_HOSTMASTER`
configuration. If provisioning this primary zone manually, create it as Native
with `SOA-EDIT-API INCREASE`, a 60-second apex SOA and NS, and IPv4 nameserver
glue. The default SOA timers are 3600, 600, 86400, and 60 seconds. Initialize the
integration with those infrastructure records only. Manage further records
through the dashboard.

Set `CERTIFICATE_MANAGEMENT_ENABLED=true` on the control panel and all edges
that should serve managed certificates. Set `EDGE_SERVICE_TOKEN` to the same
random secret of at least 32 characters on those services. It authorizes
snapshot reads and initial edge registration. Registered edges use their own
persistent credentials for certificate delivery, including after the shared
token is rotated. Generate the encryption key once
with `openssl rand -base64 32` and set `CERTIFICATE_ENCRYPTION_KEY` to that
Base64 value in the control-panel environment. Keep the key stable across
restarts so the panel can decrypt stored certificate bundles. When moving a key
from an existing file, copy its Base64 value into the new variable. The control
panel stores the encrypted ACME account key and the pending DNS cleanup record
in MongoDB. Run one issuance worker per certificate database. When upgrading
from local ACME files, the panel creates its ACME account in MongoDB on first
use. Check any old `challenge.json` for a TXT entry left by an interrupted order.

Edges use `CONTROL_PANEL_URL` for snapshots, registration, and certificate
delivery through the control panel's main `APP_URL` listener. For example, in
Compose this is `http://control-panel:9001`. The development Compose file
publishes port 9001 to host loopback. For edges on other hosts, expose the
listener on the trusted internal network and keep `/edge/v1/certificates` off
public reverse proxies. HTTP carries enrollment credentials and certificate
private keys in plaintext.

Point `CERTIFICATE_CACHE_DIR` at a separate persistent volume for each edge. On
first startup the edge creates and persists its ID and credential there,
registers over the control-panel API, and appears in the domain's **Certificates**
section. Set
`CERTIFICATE_EDGE_ID` only if you need to supply a stable ID. Use
`CERTIFICATE_ISSUING_CA_FILE` for a test issuing CA.

Proxy activation requests the certificate. For a manually configured route,
request a certificate from the domain's **Certificates** section.
All registered edges receive managed certificates, including previously issued
certificates and certificates issued with older group assignments. Existing
edges keep their identity when their persistent volume is retained. Edges report
the installed certificate version and active route over the private delivery API.
Set `EDGE_PUBLIC_IP` on each edge to its client-facing IPv4 address. The edge
reports it on enrollment and refreshes it with the same identity. Optional
`EDGE_REGION` labels the deployment in the dashboard. A blank IP keeps the edge
out of DNS answers. The control panel checks fresh route and certificate reports
and verifies HTTPS on that IP at port 443 using the hostname as SNI. It must
have network access to those public endpoints.

A new proxied hostname needs at least one ready edge. For published hostnames,
the panel reconciles the A record set with the ready addresses, independently
of admin DNS revisions. If every edge is unavailable, the A record is withdrawn
until one recovers. Recursive resolvers can retain old answers until their TTL
expires. The answer includes all ready IPv4 addresses for DNS load distribution.
The authenticated `/internal/v1/hostname-ready?hostname=...` endpoint is available
to ingress operators. Node health continues over NATS.

Renewal starts 10 days before expiry. The dashboard warns if renewal or deployment
is still pending 5 days before expiration. NATS subject
`edge.certificates.changed.v1.<edge-id>` carries the hostname and opaque version.
Edges reconcile over the control-panel API after notifications and periodically.

### Local ACME testing with Pebble

The `lab` profile adds Pebble and the sample origin to the default stack.
Generate Pebble's transport certificate and CA under `pebble/.tls`, then
start the lab and fetch the issuing root for the edge:

```bash
sh pebble/create-pebble-tls.sh
docker compose --profile lab up -d --build --wait
curl --noproxy '*' --cacert pebble/.tls/trust/transport-ca.pem \
  --resolve pebble:15000:127.0.0.1 -fsS https://pebble:15000/roots/0 \
  -o pebble/.tls/trust/issuing-ca.pem
```

Set the following environment values before recreating `control-panel` and
`edge`. Generate the two credentials once with `openssl rand -base64 32` and
the database encryption key with the same command. Keep those values stable
between restarts.

```dotenv
CERTIFICATE_MANAGEMENT_ENABLED=true
CERTIFICATE_ACME_DIRECTORY_URL=https://pebble:14000/dir
CERTIFICATE_ACME_TRANSPORT_CA_FILE=/run/pebble-trust/transport-ca.pem
CERTIFICATE_ACME_ROOT_URL=https://pebble:15000/roots/0
CERTIFICATE_ISSUING_CA_FILE=/run/pebble-trust/issuing-ca.pem
```

With those values and the three secrets set in the environment or root `.env`,
run `docker compose --profile lab up -d --wait`. Create a route such as
`app.cdn.test` with origin `http://origin:8081` and request its certificate
from the DNS page. Use `curl --resolve app.cdn.test:8080:127.0.0.1 --cacert
pebble/.tls/trust/issuing-ca.pem https://app.cdn.test:8080/image.jpg`
to try the issued certificate locally. For DNS-published proxy records, the
edge must also have a public IP reachable from the control panel on port 443.
If Pebble is restarted, fetch its issuing root again before testing new
certificates.

### 1. Clone the repo

```bash
git clone https://github.com/AmirAghaee/go-cdn-stack.git
cd go-cdn-stack
```

### 2. Run Control Panel

Make sure MongoDB and NATS are running. A `.env` file is optional; the service
uses the values documented in `control-panel/.env.example` as its defaults.

```bash
cd control-panel
go run ./cmd/control-panel
```

Create the first user from an interactive terminal before using the protected
registration API:

```bash
go run ./cmd/control-panel create-user --email admin@example.com
```

For automation, provide the password over standard input instead of a command
argument:

```bash
printf '%s\n' "$CONTROL_PANEL_USER_PASSWORD" | \
  go run ./cmd/control-panel create-user --email admin@example.com --password-stdin
```

When the Compose stack is running, the same command is available in the
control-panel container:

```bash
docker compose exec -it control-panel ./app create-user --email admin@example.com
```

After the initial user is created, `POST /api/register` requires a bearer token from
`POST /login`.

### Dashboard development

Run the control panel and its dependencies, then start the Vite development
server in a separate terminal:

```bash
cd dashboard
npm ci
npm run dev
```

The development server listens on `http://localhost:3000` and proxies
`/control-api` to the control panel at `http://127.0.0.1:9001`.

### 3. Run Edge Service

A `.env` file is optional; the service uses the values documented in
`edge/.env.example` as its defaults.

```bash
cd edge
go run ./cmd/edge
```

The internal listener (port `8090` by default) exposes `/livez` for process
liveness, `/readyz` for configuration-snapshot readiness, and `/metrics`.
Readiness becomes successful after a complete local or control-panel snapshot is
loaded, including a valid empty snapshot, and remains successful while serving a
last-known-good snapshot during transient synchronization failures.

Purge every committed cache entry for one domain from the local edge cache with:

```bash
go run ./cmd/edge purge-cache --domain cdn.example.com
```

For the Compose edge container, run:

```bash
docker compose exec edge ./app purge-cache --domain cdn.example.com
```

The command affects only that edge node's `CACHE_DIR`. It is safe to run while
the edge is serving, but the purge is best effort: already-open responses can
finish and an in-flight cache fill can publish a new entry after the scan.

### 4. Run Origin Sample

```bash
cd origin-sample
go run main.go
```

---

## ⚡ Development Notes

- Cache rules: Only `image/*`, `font/*`, `text/css`, `text/javascript`, `application/javascript`, `video/*`, and `audio/*` responses are cached.
- Non-GET requests are proxied directly to origin.
- Each cached item has metadata stored alongside the cached file (headers + expiry time).
- Edges sync CDNs from Control Panel at startup, periodically, and after NATS events.
- Edge health messages are published directly to NATS and consumed by Control Panel.

---

## 🛠️ Tech Stack

- **Languages:** Go 1.25+, TypeScript
- **Frameworks:** Gin, React, Tailwind CSS, NATS, MongoDB driver
- **Persistence:** MongoDB (control panel), disk-based cache and configuration snapshot (edge)

---

## 📌 TODO

- [ ] Expand unit and integration test coverage
- [ ] Implement cache invalidation via NATS
- [ ] Add rate limiting and logging middleware

---
