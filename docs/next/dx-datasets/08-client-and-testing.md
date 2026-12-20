---
title: "DX Dataset Vault Tutorial — 8. Go CLI Client, End-to-End Testing & Recap"
sidebar_label: "8. Go Client & Testing"
description: Run the 11-step DX Go CLI client against PostgreSQL, MinIO, and RabbitMQ, inspect live DX envelopes and Swagger UI, and compare Plain vs DX profiles.
---

# Go CLI Client, End-to-End Testing & Recap

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status.
:::

Just like Plain Shop, we test `dx-datasets-go` from end to end using a plain Go CLI client (`cmd/client/main.go`) that
proves every Data Exchange guarantee against live containers:

1. Checks `/healthz/ready` (**PostgreSQL**, **MinIO**, and **RabbitMQ** all `up`) and `/docs/openapi.json` (`200`).
2. Confirms an unauthenticated `GET /dx/v1/datasets` returns `401` (`urn:dx:as:Unauthorized`).
3. Fetches JWTs for **Provider A** (*City Mobility Board*), **Provider B** (*Clean Air Agency*), and **Consumer**.
4. Lists seeded datasets with `?page=1&size=2&sort=createdAt:desc&status=published` and checks `urn:dx:datasets:success`
   plus `paginationInfo`.
5. Proves strict list validation rejects unknown `?bogus=1` with `400` (`urn:dx:as:InvalidParamValue`).
6. Proves a Consumer calling `POST /dx/v1/datasets` gets `403` (`urn:dx:as:Forbidden`).
7. Provider A registers a new draft dataset (`201`, `urn:dx:datasets:created`).
8. Proves **organisation isolation**: Provider B trying to publish Provider A's draft gets `403`, and Consumer trying
   to view the draft gets `404` (`urn:dx:rs:ResourceNotFound`).
9. Provider A uploads a 79-byte CSV sample file (`PUT /dx/v1/datasets/{id}/file`) into MinIO.
10. Provider A publishes the dataset (`POST /dx/v1/datasets/{id}/publish`).
11. Consumer streams the CSV back (`GET /dx/v1/datasets/{id}/file`) and verifies a byte-for-byte match!

## 1. Run the full DX stack end to end

Open three terminals in `examples/dx-datasets-go/`:

```bash
# Terminal 1: start PostgreSQL 16, MinIO (+ "datasets" bucket), and RabbitMQ 3.13, then start devauth
docker compose up -d
go run ./cmd/devauth
```

```bash
# Terminal 2: inspect the resolved DX stack, then start dx-datasets-go
DX_BOOT_MODE=config-check go run ./cmd/server
go run ./cmd/server
```

```bash
# Terminal 3: run all 11 DX end-to-end checks!
go run ./cmd/client
```

### Real output from `DX_BOOT_MODE=config-check`

```text
profile dx — DX platform conventions
KIND       DRIVER                                                      CHOSEN BY  START WAVE  ALSO AVAILABLE
database   postgres (PostgreSQL)                                       profile    1
cache      off                                                                                memory, redis (opt-in)
events     rabbitmq (RabbitMQ)                                         config     1           memory
storage    minio (MinIO)                                               config     1           memory, s3 (opt-in)
search     off                                                                                memory, elasticsearch (opt-in)
identity   dx (DX gateway headers + workload identity + Keycloak JWT)  profile    1           keycloak, oidc
api        dx (DX envelope and urn:dx errors)                          profile    1           envelope, plain
logging    slog (built in)
telemetry  OpenTelemetry (built in)

dx-datasets-go: config ok (DX_BOOT_MODE=config-check — not starting)
```

### Real output from `cmd/client`

```text
1. Checking /healthz/ready and /docs/openapi.json ...
   Ready (200): {"status":"up","checks":[{"name":"minio","status":"up","took":"3ms"},{"name":"postgres","status":"up","took":"1ms"},{"name":"rabbitmq","status":"up","took":"0s"}]}
   OpenAPI spec served cleanly (200, 4166 bytes)
2. Calling GET /dx/v1/datasets without a token (expect 401) ...
   Blocked (401): {"type":"urn:dx:as:Unauthorized","title":"Not Authorized","detail":"missing Authorization header"}
3. Fetching Provider A, Provider B, and Consumer JWTs via devauth ...
4. Listing published datasets as Consumer (GET /dx/v1/datasets?page=1&size=2&sort=createdAt:desc&status=published) ...
   Envelope type=urn:dx:datasets:success totalCount=2 page=1/1
   - aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2 Urban Air Quality Index Stations   [environment] (Clean Air Agency)
   - aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1 City Bus Live Ridership 2026       [mobility] (City Mobility Board)
5. Testing strict list contract with unknown ?bogus=1 (expect 400) ...
   Rejected (400): {"type":"urn:dx:as:InvalidParamValue","title":"Bad Request","detail":"paging: bogus: unknown query parameter"}
6. Trying POST /dx/v1/datasets as Consumer (expect 403) ...
   Blocked (403): {"type":"urn:dx:as:Forbidden","title":"Forbidden","detail":"you do not have access to this resource"}
7. Creating draft dataset as Provider A (City Mobility Board) ...
   Created (201) type=urn:dx:datasets:created id=b1f6b42d-... org="City Mobility Board" status=draft
8. Verifying organisation isolation (Provider B publish -> 403, Consumer get draft -> 404) ...
   Cross-org publish blocked (403): {"type":"urn:dx:as:Forbidden","title":"Forbidden","detail":"only a provider in the owning organisation may modify this dataset"}
   Draft hidden from Consumer (404): {"type":"urn:dx:rs:ResourceNotFound","title":"Not Found","detail":"not found"}
9. Uploading CSV sample file to MinIO/S3 (PUT /dx/v1/datasets/{id}/file) ...
   Uploaded "metro-footfall.csv" (79 bytes)
10. Publishing dataset as Provider A (POST /dx/v1/datasets/{id}/publish) ...
    Published cleanly (200)
11. Downloading CSV sample file as Consumer (GET /dx/v1/datasets/{id}/file) ...
    Downloaded 79 bytes — matches uploaded CSV byte for byte!

ALL DX CHECKS PASSED
```

While the server is running, you can also open:

- **Swagger UI:** `http://localhost:8082/docs/`
- **MinIO Console:** `http://localhost:9001` (`minioadmin` / `minioadmin-local`) — browse the `datasets` bucket to see
  `orgs/11111111-.../datasets/.../metro-footfall.csv`
- **RabbitMQ Management UI:** `http://localhost:15672` (`guest` / `guest`) — inspect the `auditing` exchange
- **Prometheus metrics:** `http://localhost:8082/metrics`

Press `Ctrl+C` in Terminal 2 and watch `bootstrap.Run` drain HTTP and close MinIO → RabbitMQ → PostgreSQL in reverse
start order (~2.3 ms total):

```text
level=INFO msg="shutting down" cause="stop signal"
level=INFO msg="http drained" took=120.1µs
level=INFO msg="workers stopped" took=20.0µs
level=INFO msg=closed name="storage: minio" took=747ns
level=INFO msg=closed name="events: rabbitmq" took=1.6ms
level=INFO msg=closed name="database: postgres" took=144.1µs
level=INFO msg=closed name=observability took=991ns
level=INFO msg=stopped took=2.3ms
```

### Zero-MinIO / Zero-RabbitMQ mode and cleanup

You can run the exact same binary with only PostgreSQL running:

```bash
STACK_STORAGE=memory STACK_EVENTS=memory go run ./cmd/server
go run ./cmd/client
```

When finished, tear down all local Docker containers:

```bash
docker compose --profile keycloak down -v
```

## 2. Run the full quality gate locally

Before opening a pull request on any DX Go service, run all four standard checks:

```bash
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check
GOWORK=off golangci-lint run ./...
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx vet ./...
GOWORK=off go test -race -count=1 -v ./...
```

## 3. Two tutorials, one SDK: Plain vs DX recap

You have now seen both sides of `dx-common-go` (`dev-next`):

| Area | [Tutorial 1: Plain Shop](../plain-shop/01-overview.md) | Tutorial 2: DX Dataset Vault (this tutorial) |
|---|---|---|
| **Profile** | `profile.Plain()` | `profile.DX()` |
| **Opt-in driver modules** | `drivers/amqp`, `drivers/redis` | `drivers/s3` (MinIO), `drivers/amqp` |
| **Wire format** | Plain JSON + RFC 9457 Problem Details | DX envelopes (`urn:dx:datasets:*`) + `urn:dx:as:*` / `urn:dx:rs:*` errors |
| **Identity** | Direct `oidc` / `keycloak` JWT | `stack.identity: dx` (Gateway `X-Subject-*` + Workload Verifier + Keycloak JWT) |
| **Access control** | `httpx.Public()`, `httpx.Actor`, `httpx.Roles("admin")` | `dxaccess` roles (`provider`, `consumer`, `cos_admin`) + multi-organisation isolation |
| **Key patterns** | Atomic inventory locks (`ForUpdate`), `AfterCommit` events, Redis `cache.GetOrLoad` | Strict `ListContract` (`paging` + `filter`), MinIO streaming (`HandleRaw` + `Streaming()`), `OpenAPI` + `AssertNoDrift`, `platform/audit`, hands-on `dx lint config` + `dx vet` |

Notice what stayed **identical** across both applications: `bootstrap.Run`, `config.Base`, `log/slog` correlation,
`dxsql.Repo`, `app.Transactions().Do`, `httpx.Handle`, `/healthz/live`, `/healthz/ready`, `/metrics`, clean reverse
shutdown, and `STACK_<KIND>=memory` overrides. Learn the SDK once, and you can build both standalone Go APIs and full
Data Exchange services with the same clean, readable code.
