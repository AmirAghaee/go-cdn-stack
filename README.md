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
docker compose up --build
```

Open the dashboard at [http://localhost:3000](http://localhost:3000). The
dashboard proxies API requests to the control-panel container, so no separate
browser-side API configuration is required.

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

### Local edge HTTPS demo

Run the following from the repository root with OpenSSL and a Docker Compose
version that supports `!reset` and `!override`. Start with a new `.local-tls`
directory. These commands create a 30-day local CA and a 7-day certificate for
`app.cdn.test`.

```bash
(
  set -eu
  umask 077
  mkdir .local-tls
  openssl req -x509 -newkey rsa:3072 -nodes -days 30 -sha256 \
    -subj '/CN=Go CDN Local CA' \
    -addext 'basicConstraints=critical,CA:TRUE,pathlen:0' \
    -addext 'keyUsage=critical,keyCertSign,cRLSign' \
    -keyout .local-tls/ca.key -out .local-tls/ca.pem
  openssl req -new -newkey rsa:2048 -nodes -subj '/CN=app.cdn.test' \
    -keyout .local-tls/edge.key -out .local-tls/edge.csr
  printf '%s\n' 'basicConstraints=critical,CA:FALSE' \
    'keyUsage=critical,digitalSignature,keyEncipherment' \
    'extendedKeyUsage=serverAuth' 'subjectAltName=DNS:app.cdn.test' \
    > .local-tls/edge.ext
  openssl x509 -req -in .local-tls/edge.csr -CA .local-tls/ca.pem \
    -CAkey .local-tls/ca.key -CAcreateserial -days 7 -sha256 \
    -extfile .local-tls/edge.ext -out .local-tls/edge.pem
)
```

The CA key stays on the host. Compose mounts the leaf key and certificate
read-only. The leaf is signed directly by the root CA, so its PEM file is
sufficient for the server certificate chain. Keep `.local-tls` private. On a
standalone edge, set both `TLS_CERT_FILE` and `TLS_KEY_FILE` for TLS 1.2 or newer
on the public listener, or leave both empty for HTTP. The edge loads the pair
at startup. After replacing the files, restart a standalone edge or recreate the
edge container to pick up the replacement bind mounts.

```bash
compose_https() {
  docker compose -p go-cdn-https -f docker-compose.yml -f docker-compose.https.yml "$@"
}
compose_https up -d --build --wait
compose_https exec control-panel ./app create-user --email https-admin@example.test
```

Sign in at [http://127.0.0.1:13000](http://127.0.0.1:13000) and create an active
CDN for `app.cdn.test` with origin `http://origin:8081` and a cache TTL of `300`
seconds. The sample origin is on a dedicated internal network. The edge allows
its private address through `172.30.251.2/32`. The dashboard, edge HTTPS endpoint,
and edge health/metrics listener are published on loopback.

Wait for the route to appear in the edge snapshot. Then, on the demo's cold cache,
fetch the image twice. `--resolve` supplies the local IP while preserving the name
used for certificate validation and routing.

```bash
curl -fsS http://127.0.0.1:18090/readyz
compose_https exec -T edge grep -q 'app.cdn.test' /root/cache/cdns.json

fetch_https() {
  curl --noproxy app.cdn.test --cacert .local-tls/ca.pem \
    --resolve app.cdn.test:8443:127.0.0.1 -fsS "$@"
}
fetch_https -o /tmp/go-cdn-first.jpg https://app.cdn.test:8443/image.jpg
fetch_https -o /tmp/go-cdn-second.jpg https://app.cdn.test:8443/image.jpg
cmp origin-sample/public/image.jpg /tmp/go-cdn-first.jpg
cmp /tmp/go-cdn-first.jpg /tmp/go-cdn-second.jpg
curl -fsS http://127.0.0.1:18090/metrics | grep 'app.cdn.test' | \
  grep -E '^edge_(cache_hits|cache_misses|origin_requests)_total'
compose_https logs origin
```

The hit, miss, and successful origin request counters each increase by one. The
origin logs one `GET /image.jpg`. To exercise host rejection, create an inactive
CDN for `inactive.cdn.test` with the distinct origin URL `http://origin:8081/`.
Keep the TLS URL unchanged and pass `--http1.1 -H 'Host: inactive.cdn.test'` to
`fetch_https`. Repeat with `Host: unknown.cdn.test`. Both requests return 502
and generate no entries in the origin access log.

To check last-known-good recovery, stop `control-panel` and `nats` in this
project, fetch the same image and an uncached URI such as `/image.jpg?offline=1`,
then restart the edge. Once `/readyz` returns 200, repeat the fetch with a new
query value while both dependencies remain stopped. Use
`compose_https start nats control-panel` to restore them. Use `compose_https down`
to stop the demo and retain its volumes.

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
