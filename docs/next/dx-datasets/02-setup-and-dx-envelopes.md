---
title: "DX Dataset Vault Tutorial — 2. Setup, PostgreSQL Seed & DX Envelopes"
sidebar_label: "2. Setup & DX Envelopes"
description: Scaffold dx-datasets-go on profile.DX(), seed multi-organisation datasets in PostgreSQL, and understand DX response envelopes and urn:dx error types.
---

# Setup, PostgreSQL Seed & DX Envelopes

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status, or read the
official [Profiles Reference](https://datakaveri.github.io/dx-common-go-docs/next/profiles) and
[Response Styles](https://datakaveri.github.io/dx-common-go-docs/next/response-styles) docs in `dx-common-go-docs` for
every `profile.DX()` and `style.Config` detail.
:::

We begin with **PostgreSQL only** — no MinIO and no RabbitMQ yet. By the end of this chapter you will have a working DX
service booting under `profile.DX()`, seeded with datasets from two organisations, and emitting standard DX envelopes
and `urn:dx` errors automatically.

## 1. Create the project layout

```text
dx-datasets-go/
    cmd/
        server/
            main.go          # declarative DX bootstrap
    internal/
        datasets/            # domain models, visibility rules, HTTP handlers
    migrations/
        0001_datasets.up.sql
        0001_datasets.down.sql
        0002_seed_datasets.up.sql
        0002_seed_datasets.down.sql
    compose.yaml             # local Docker containers
    config.yaml              # server and DX stack settings
    embed.go                 # embeds migrations/*.sql (and later openapi.yaml)
    go.mod
```

Start `go.mod` with only core `dx-common-go` and `google/uuid` (we will opt into `drivers/s3` and `drivers/amqp` in
Parts 5 and 6):

```go title="go.mod"
module github.com/datakaveri/dx-datasets-go

go 1.26.5

require (
    github.com/datakaveri/dx-common-go v0.0.0
    github.com/google/uuid v1.6.0
)

// Local dev-next replacement while dx-common-go awaits v1.0.0 tagging.
// Remove this line and pin v1.0.0 once released.
replace github.com/datakaveri/dx-common-go => ../../../cdpg-claude/dx-common-go
```

## 2. Start PostgreSQL and seed starter datasets

Create `compose.yaml` with PostgreSQL 16 on host port `5434` (kept separate from Plain Shop's `5433` so both tutorials
never collide):

```yaml title="compose.yaml"
services:
  postgres:
    image: postgres:16-alpine
    environment:
      # Local demo credentials only; never use these outside local Docker.
      POSTGRES_USER: dx
      POSTGRES_PASSWORD: dx-local-password
      POSTGRES_DB: dx_datasets
    ports:
      - "5434:5432"
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U dx -d dx_datasets"]
      interval: 5s
      timeout: 3s
      retries: 10
```

Start PostgreSQL:

```bash
docker compose up -d --wait
```

Now write the schema migration. Notice `org_id` and `org_name` live directly on every row — in a multi-organisation
Data Exchange service, organisation ownership is a first-class column, never an afterthought:

```sql title="migrations/0001_datasets.up.sql"
-- Dataset metadata table owned by the DX Dataset Vault service.
CREATE TABLE IF NOT EXISTS datasets (
    id                TEXT PRIMARY KEY,
    title             TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    category          TEXT NOT NULL CHECK (category IN ('mobility', 'environment', 'energy', 'weather')),
    status            TEXT NOT NULL CHECK (status IN ('draft', 'published')),
    org_id            TEXT NOT NULL,
    org_name          TEXT NOT NULL,
    owner_id          TEXT NOT NULL,
    file_key          TEXT NOT NULL DEFAULT '',
    file_name         TEXT NOT NULL DEFAULT '',
    file_content_type TEXT NOT NULL DEFAULT '',
    file_size         BIGINT NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_datasets_org_status_created
    ON datasets (org_id, status, created_at DESC);
```

```sql title="migrations/0001_datasets.down.sql"
DROP TABLE IF EXISTS datasets;
```

Next, seed three starter datasets across two organisations — two `published` and one `draft` owned by *Clean Air
Agency* — so paging, filtering, and cross-organisation draft hiding work immediately:

```sql title="migrations/0002_seed_datasets.up.sql"
INSERT INTO datasets (
    id, title, description, category, status,
    org_id, org_name, owner_id, created_at
) VALUES
    (
        'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1',
        'City Bus Live Ridership 2026',
        'Daily boarding counts across 42 municipal bus corridors.',
        'mobility',
        'published',
        '11111111-1111-4111-8111-111111111111',
        'City Mobility Board',
        '33333333-3333-4333-8333-333333333331',
        now() - interval '3 days'
    ),
    (
        'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2',
        'Urban Air Quality Index Stations',
        'Hourly PM2.5 and NO2 readings from 18 city monitoring stations.',
        'environment',
        'published',
        '22222222-2222-4222-8222-222222222222',
        'Clean Air Agency',
        '33333333-3333-4333-8333-333333333332',
        now() - interval '2 days'
    ),
    (
        'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3',
        'Smart Grid Feeder Load (Internal Draft)',
        'Unpublished feeder load telemetry kept visible only to Clean Air Agency.',
        'energy',
        'draft',
        '22222222-2222-4222-8222-222222222222',
        'Clean Air Agency',
        '33333333-3333-4333-8333-333333333332',
        now() - interval '1 day'
    )
ON CONFLICT (id) DO NOTHING;
```

Embed the migrations in `embed.go`:

```go title="embed.go"
package dxdatasets

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
```

## 3. Understand DX Envelopes and `urn:dx` URNs

Before writing our first handler, see how **DX responses** differ from Plain Shop (see also
[API Standards](https://datakaveri.github.io/cdpg-docs/docs/develop/api-standards),
[Error Responses](https://datakaveri.github.io/cdpg-docs/docs/api-reference/error-responses), and
[API and transport conventions](../../standards/api-transports.md)).

Every JSON response from a DX service carries a `type` field formatted as a **URN** (Uniform Resource Name):

| Outcome | HTTP status | `type` URN emitted by SDK | Meaning |
|---|---|---|---|
| Read / update OK | `200 OK` | `urn:dx:datasets:success` | Service-scoped success (`httpx.WithURNs("datasets")`) |
| Resource created | `201 Created` | `urn:dx:datasets:created` | Service-scoped creation (`httpx.Created[T]`) |
| Validation / bad query | `400 Bad Request` | `urn:dx:as:InvalidParamValue` | Fleet-wide Auth/API Server validation error |
| Missing or bad token | `401 Unauthorized` | `urn:dx:as:Unauthorized` | Fleet-wide authentication failure |
| Wrong role or wrong org | `403 Forbidden` | `urn:dx:as:Forbidden` | Fleet-wide authorization failure |
| Missing or hidden row | `404 Not Found` | `urn:dx:rs:ResourceNotFound` | Fleet-wide Resource Server not-found error |

Why does `dx-common-go` separate **service-scoped success URNs** (`urn:dx:<service>:success`) from **fleet-wide error
URNs** (`urn:dx:as:...`, `urn:dx:rs:...`)?

- **Errors are shared across the platform** so every UI and client handles `urn:dx:as:Unauthorized` or
  `urn:dx:rs:ResourceNotFound` identically regardless of which microservice answered.
- **Successes name your service** (`datasets`) via `httpx.WithURNs("datasets")`, so you never have to hardcode URN
  constants inside the shared SDK.

## 4. Configure and boot `profile.DX()`

Look at what happens when you switch `Profile: profile.Plain()` to **`Profile: profile.DX()`**. By default,
`profile.DX()` turns on **three** components:

1. `database: postgres`
2. `identity: dx` (which requires an explicit `workload_verifier.enforcement` choice — we will set up full DX identity
   in Part 3; for this first smoke boot we set `stack.identity: off` temporarily or configure `workload_verifier` right
   away)
3. `api: dx` (DX envelopes + `urn:dx` errors)

Create a starter `config.yaml`:

```yaml title="config.yaml (Part 2 starter)"
server:
  port: 8082
  drain_delay: 0s

log_level: info
log_format: console
schema_mode: migrate

# Temporarily disable identity only for this Part 2 smoke boot.
# We turn DX identity back on in Part 3.
stack:
  identity: off

postgres:
  dsn: postgres://dx:dx-local-password@localhost:5434/dx_datasets?sslmode=disable
```

In `internal/datasets/handler.go`, pass **`httpx.WithURNs("datasets")`** when wrapping handlers with `httpx.Handle`:

```go
urns := httpx.WithURNs("datasets")

httpx.GET("/{id}", httpx.Handle(h.get, urns), httpx.Public())
```

Run `DX_BOOT_MODE=config-check go run ./cmd/server` and start the server (`go run ./cmd/server`). Now call
`GET /dx/v1/datasets/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1` and `GET /dx/v1/datasets/missing`:

```json title="200 OK — DX success envelope"
{
    "type": "urn:dx:datasets:success",
    "title": "Success",
    "result": {
        "id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
        "title": "City Bus Live Ridership 2026",
        "category": "mobility",
        "status": "published",
        "orgId": "11111111-1111-4111-8111-111111111111",
        "orgName": "City Mobility Board"
    }
}
```

```json title="404 Not Found — DX error envelope"
{
    "type": "urn:dx:rs:ResourceNotFound",
    "title": "Not Found",
    "detail": "not found"
}
```

You wrote **zero** envelope structs and **zero** error-mapping boilerplate. Switching from `profile.Plain()` to
`profile.DX()` plus `httpx.WithURNs("datasets")` gave you the full Data Exchange wire contract automatically.

Next: let's remove `stack.identity: off` and wire real DX identity, roles, and multi-organisation isolation in
[Part 3 — DX Identity, Roles & Organisation Isolation](03-dx-identity-and-orgs.md).
