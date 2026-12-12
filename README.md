# Go CDN Stack

A CDN with a Go management API, a Go edge proxy, and a React administration dashboard.

| Component | Role |
| --- | --- |
| [Control panel](control-panel/) | Stores CDN configuration in MongoDB, manages users, and receives edge health over NATS. Integrates with PowerDNS for authoritative DNS and optionally manages TLS certificates. |
| [Edge](edge/) | Serves requests from a local configuration snapshot and disk cache. Fetches cache misses directly from the configured origin. |
| [Dashboard](dashboard/) | Manages CDN routes, DNS zones, certificates, and users, and displays edge health. |
| [Sample origin](origin-sample/) | Serves fixture images, JSON, and video for local testing. |

The edge refreshes its snapshot at startup, every 60 seconds by default, and after NATS notifications. It keeps serving from the last valid snapshot if refreshes fail. Client requests use the in-memory snapshot.

## Run locally

From the repository root, start the stack with Docker Compose and create the first dashboard user. The user command prompts for a password.

```bash
docker compose up -d --build --wait
docker compose exec control-panel ./app create-user --email admin@example.test
```

Sign in to the dashboard with that account. The dashboard proxies API requests through `/control-api`.

| Service | Default host address |
| --- | --- |
| Dashboard | [http://localhost:3000](http://localhost:3000) |
| Control-panel API | `http://127.0.0.1:9001` |
| Edge traffic | `http://127.0.0.1:8080` |
| Edge health and metrics | `http://127.0.0.1:8090` |
| PowerDNS authoritative DNS | `127.0.0.1:1053` (UDP and TCP) |
| Prometheus | [http://localhost:9090](http://localhost:9090) |
| Grafana | [http://localhost:3001](http://localhost:3001) |

Compose binds these ports to loopback. MongoDB, NATS, and the PowerDNS management API are reachable on the Compose networks. The default credentials are for local development. Copy [`.env.example`](.env.example) to `.env` to override ports and settings.

### Try a CDN route

Start the sample origin without starting the ACME test server.

```bash
docker compose --profile lab up -d --build origin
```

In **CDN Management → Add CDN**, create an active route for `app.cdn.test` with origin `http://origin:8081` and a cache TTL of 60 seconds. Send two requests within that TTL.

```bash
curl --noproxy '*' -fsS -D - -o /dev/null --resolve app.cdn.test:8080:127.0.0.1 \
  http://app.cdn.test:8080/image.jpg
curl --noproxy '*' -fsS -D - -o /dev/null --resolve app.cdn.test:8080:127.0.0.1 \
  http://app.cdn.test:8080/image.jpg
```

On an empty cache, the first request fetches the image from the origin. A cache hit includes the `Age` response header. The example uses Compose's default HTTP mode and resolves the hostname locally with curl.

## Edge operation

- `/livez` checks the edge process. `/readyz` succeeds once the edge has loaded a valid snapshot, including an empty one. `/metrics` exposes Prometheus metrics. All three are on the internal listener.
- The edge caches eligible `200 OK` responses to GET requests for images, fonts, CSS, JavaScript, video, and audio. The cache key includes the normalized hostname, full request URI, and `Accept-Encoding`. The route TTL caps freshness, and a TTL of zero disables cache fills. Requests with authorization, cookies, range headers, or conditional headers bypass the cache. Responses with `Set-Cookie` or unsupported `Vary` headers are ineligible.
- Choose **Proxy only**, **Standard cache**, or **Selective cache** on a CDN route or its proxied DNS record. Proxy-only mode bypasses the disk cache even with a positive saved TTL. In selective mode, all configured filters must match. Use an exact path or a prefix such as `/media/*`, an origin media type such as `image/*`, or file extensions such as `.jpg, .jpeg`. Upgrade edges before enabling explicit modes or filters so they apply the policy from the snapshot.
- To purge a domain on the local Compose edge, run `docker compose exec edge ./app purge-cache --domain app.cdn.test`. The purge affects that node's committed entries. An in-flight fill can still write an entry after the purge.
- Prometheus scrapes every 15 seconds and retains data for 30 days. Add reachable edge listeners to [`prometheus/targets/edge.json`](prometheus/targets/edge.json). Its `edge_node` labels populate the filter in Grafana's **CDN Edge Overview** dashboard. The local Grafana login is `admin` with the password set by `GRAFANA_ADMIN_PASSWORD` (default `admin`).

## DNS and managed HTTPS

Compose initializes the `cdn.test` zone. Query PowerDNS directly to see its authoritative answers.

```bash
dig @127.0.0.1 -p 1053 cdn.test SOA +norecurse
dig @127.0.0.1 -p 1053 sample.cdn.test A +norecurse
```

- In **Domains**, add zones, edit draft records, publish revisions, or roll back. DNS-only records support `A`, `AAAA`, `CNAME`, `TXT`, and `MX`. For public zones, configure `DNS_MANAGED_NAMESERVERS` before adding the zone and verify authoritative answers before delegating it at the registrar.
- With certificate management enabled, enabling proxy on an `A` record prepares a CDN route and requests a certificate. Remove a matching `AAAA` record before proxying the hostname. The control panel publishes ready edge IPv4 addresses after verifying the route and certificate over HTTPS on port 443. If no edge is ready for an already-published hostname, the panel withdraws its proxied `A` answer until an edge recovers.
- To retire a proxied route, publish its DNS removal or replacement first. The control panel blocks retirement while DNS still references the route or the previous records' TTLs are still in effect.

Set `CERTIFICATE_MANAGEMENT_ENABLED=true` on the control panel and each participating edge. This switches the edge traffic listener to HTTPS. The control panel requires distinct `JWT_SECRET` and `EDGE_SERVICE_TOKEN` values of at least 32 characters and a stable `CERTIFICATE_ENCRYPTION_KEY` that decodes to 32 bytes from Base64. Generate each value independently with `openssl rand -base64 32`. Set the same `EDGE_SERVICE_TOKEN` on the control panel and edges for snapshot reads and initial enrollment. Give each edge a separate persistent `CERTIFICATE_CACHE_DIR` for its identity and certificates.

For public DNS proxying, set each edge's client-facing IPv4 address in `EDGE_PUBLIC_IP` and make port 443 reachable from the control panel. For public issuance, delegate the zone to its authoritative nameservers so the ACME provider can resolve its DNS-01 records. Keep certificate delivery endpoints on a private network and use HTTPS for `CONTROL_PANEL_URL` between hosts to protect enrollment credentials and private keys.

### Test HTTPS locally with Pebble

Generate Pebble's transport certificate, start its lab service, and fetch the CA used to sign domain certificates.

```bash
sh pebble/create-pebble-tls.sh
docker compose --profile lab up -d --wait pebble
curl --noproxy '*' --cacert pebble/.tls/trust/transport-ca.pem \
  --resolve pebble:15000:127.0.0.1 -fsS https://pebble:15000/roots/0 \
  -o pebble/.tls/trust/issuing-ca.pem
```

Set the three secrets described above and add these values to the root `.env`.

```dotenv
CERTIFICATE_MANAGEMENT_ENABLED=true
CERTIFICATE_ACME_DIRECTORY_URL=https://pebble:14000/dir
CERTIFICATE_ACME_TRANSPORT_CA_FILE=/run/pebble-trust/transport-ca.pem
CERTIFICATE_ACME_ROOT_URL=https://pebble:15000/roots/0
CERTIFICATE_ISSUING_CA_FILE=/run/pebble-trust/issuing-ca.pem
```

Run `docker compose --profile lab up -d --build --wait`. Create the first dashboard user and the sample route if needed. Open **Domains → cdn.test → Certificates** and request a certificate for `app.cdn.test`. Once the edge installs it, test with curl.

```bash
curl --noproxy '*' --resolve app.cdn.test:8080:127.0.0.1 \
  --cacert pebble/.tls/trust/issuing-ca.pem -fsS -o /dev/null \
  https://app.cdn.test:8080/image.jpg
```

Fetch Pebble's issuing CA again after restarting it.

## API and development

`POST /login` issues an administrator JWT. Administration routes under `/api` require that JWT, including `POST /api/register`. Use `create-user` to bootstrap the first account. The edge reads configuration from `GET /edge/v1/snapshot` using its separate service token.

For Go development, the control-panel and edge modules require Go 1.27.1 or later. Run the services from their module directories with `go run ./cmd/control-panel` and `go run ./cmd/edge`. Run the sample origin from `origin-sample/` with `go run .`. A host-run control panel needs reachable MongoDB and NATS instances. See the [control-panel settings](control-panel/.env.example) and [edge settings](edge/.env.example) for connection details and defaults.

For dashboard development, run `npm ci` and `npm run dev` in `dashboard/`. Vite serves on port 3000 by default and proxies `/control-api` to `http://127.0.0.1:9001`.

Run the repository checks from the root.

```bash
(cd control-panel && go test ./... && go vet ./...)
(cd edge && go test ./... && go vet ./...)
docker compose config --quiet
docker compose --profile lab config --quiet
git diff --check
```
