---
title: "Plain Shop Tutorial — 2. Setup, PostgreSQL & Seed Migrations"
sidebar_label: "2. Setup, PostgreSQL & Seeding"
description: Scaffold Plain Shop, run PostgreSQL in Docker, write schema and seed SQL migrations, and boot your first production-ready server with profile.Plain().
---

# Setup, PostgreSQL & Seed Migrations

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status, or open the
official [Profiles Reference](https://datakaveri.github.io/dx-common-go-docs/next/profiles) and
[The Stack](https://datakaveri.github.io/dx-common-go-docs/next/stack) docs in `dx-common-go-docs` to inspect every
`bootstrap.Spec` and `profile.Plain()` parameter.
:::

We start small: **only PostgreSQL** and a skeleton Go server. No RabbitMQ and no Keycloak yet — we will add each one
later when we hit the problem it solves.

By the end of this chapter you will have:

- a running PostgreSQL 16 container in Docker;
- two numbered **SQL migrations** (versioned SQL scripts that create and update database tables safely): one for the
  schema and one that seeds starter products;
- a running Go server using `profile.Plain()` with structured logs, `/healthz/live`, `/healthz/ready`, `/metrics`, and
  graceful shutdown — in about 45 lines of Go.

## 1. Create the project layout

Create a new folder for your project. Keep the structure flat and obvious:

```text
plain-shop-go/
    cmd/
        server/
            main.go          # application entry point (wiring only)
    internal/
        shop/                # domain models, business rules, HTTP handlers
    migrations/
        0001_schema.up.sql
        0001_schema.down.sql
        0002_seed_products.up.sql
        0002_seed_products.down.sql
    compose.yaml             # local Docker services
    config.yaml              # server and SDK stack settings
    go.mod
    migrations.go            # embeds migrations/*.sql into the binary
```

Create `go.mod`. Because `dx-common-go` is currently on `dev-next` awaiting `v1.0.0` tagging, point the `replace` line
at your local `dx-common-go` checkout (adjust the relative path to match where you cloned it):

```go title="go.mod"
module github.com/datakaveri/plain-shop-go

go 1.26.5

require github.com/datakaveri/dx-common-go v0.0.0

// Local dev-next replacement while dx-common-go awaits v1.0.0 tagging.
// Remove this line and pin v1.0.0 once released.
replace github.com/datakaveri/dx-common-go => ../../../cdpg-claude/dx-common-go
```

Notice what is **not** in `go.mod`: no AWS SDK, no Redis, no Elasticsearch, no RabbitMQ yet, no web framework like Gin,
and no third-party logger like Zap. Core `dx-common-go` stays light.

## 2. Start PostgreSQL in Docker

Create `compose.yaml` with just PostgreSQL 16. We map container port `5432` to host port `5433` so it never collides
with a local Postgres instance you may already have running:

```yaml title="compose.yaml"
services:
  postgres:
    image: postgres:16-alpine
    environment:
      # Local demo credentials only; never use these outside local Docker.
      POSTGRES_USER: shop
      POSTGRES_PASSWORD: shop-local-password
      POSTGRES_DB: shop
    ports:
      - "5433:5432"
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U shop -d shop"]
      interval: 5s
      timeout: 3s
      retries: 10
```

Start the container and wait until its health check passes:

```bash
docker compose up -d --wait
```

## 3. Write the schema and seed migrations

A **migration** is a numbered pair of SQL files: an `.up.sql` file that moves the database forward, and a `.down.sql`
file that undoes it. The SDK tracks which migrations have already run in a history table
(`schema_migrations_plain_shop`), so every migration runs **exactly once** in order.

First, define the `products` and `orders` tables. Notice two production habits built straight into the SQL:

- **Store money as integer cents (`price_cents`, `total_cents`)** rather than floating-point numbers (`FLOAT`), so
  `$16.50 * 3` never suffers from binary rounding errors.
- **Enforce `CHECK (stock >= 0)` in the database** as a final safety net against negative inventory.

```sql title="migrations/0001_schema.up.sql"
-- Core e-commerce tables: products (inventory) and customer orders.
CREATE TABLE IF NOT EXISTS products (
    id          TEXT PRIMARY KEY,
    sku         TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    price_cents INTEGER NOT NULL CHECK (price_cents > 0),
    stock       INTEGER NOT NULL CHECK (stock >= 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS orders (
    id             TEXT PRIMARY KEY,
    product_id     TEXT NOT NULL REFERENCES products(id),
    customer_id    TEXT NOT NULL,
    customer_email TEXT NOT NULL,
    quantity       INTEGER NOT NULL CHECK (quantity > 0),
    total_cents    INTEGER NOT NULL CHECK (total_cents > 0),
    status         TEXT NOT NULL CHECK (status IN ('placed', 'confirmed')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_orders_customer_created
    ON orders (customer_id, created_at DESC);
```

```sql title="migrations/0001_schema.down.sql"
DROP TABLE IF EXISTS orders;
DROP TABLE IF EXISTS products;
```

Next, add a second migration that **seeds** four starter products. Using `ON CONFLICT (sku) DO NOTHING` makes the seed
safe even if rows already exist:

```sql title="migrations/0002_seed_products.up.sql"
-- Starter catalog seed. ON CONFLICT keeps the migration safe if rows already exist.
INSERT INTO products (id, sku, name, price_cents, stock) VALUES
    ('prod-keyboard', 'KB-MECH-01',  'Mechanical Keyboard', 8999, 15),
    ('prod-hub',      'HUB-USBC-01', 'USB-C 7-in-1 Hub',    4500, 25),
    ('prod-mug',      'MUG-CER-01',  'Ceramic Coffee Mug',  1650, 40),
    ('prod-lamp',     'LAMP-DSK-01', 'LED Desk Lamp',       3499, 10)
ON CONFLICT (sku) DO NOTHING;
```

```sql title="migrations/0002_seed_products.down.sql"
DELETE FROM products
WHERE sku IN ('KB-MECH-01', 'HUB-USBC-01', 'MUG-CER-01', 'LAMP-DSK-01');
```

Embed the SQL files into your compiled Go binary using Go's `embed` package so a deployment never forgets to copy SQL
files next to the executable:

```go title="migrations.go"
// Package plainshop holds embedded SQL migrations shared by the server and tests.
package plainshop

import "embed"

// Migrations contains the numbered schema and seed SQL files.
// Embedding them in the binary means a deploy never ships code without its SQL.
//
//go:embed migrations/*.sql
var Migrations embed.FS
```

## 4. Configure the server

Create `config.yaml`. A **DSN** (Data Source Name) is the connection string that tells the database driver where
PostgreSQL lives and which credentials and database name to use:

```yaml title="config.yaml"
server:
  port: 8080
  drain_delay: 0s

log_level: info
log_format: console

# Apply SQL migrations automatically on start-up.
# In production, run migrations once as a dedicated deploy job instead.
schema_mode: migrate

postgres:
  dsn: postgres://shop:shop-local-password@localhost:5433/shop?sslmode=disable
```

Notice we did not even write a `stack:` block yet! That is because `profile.Plain()` turns on `database: postgres` and
`api: plain` by default, and leaves everything else off until you ask for it.

## 5. Boot your first server

Create `cmd/server/main.go`. For now we pass no business routes yet — just the SDK router so we can see what the SDK
gives us on day zero:

```go title="cmd/server/main.go"
package main

import (
    "context"
    "net/http"

    "github.com/datakaveri/dx-common-go/platform/bootstrap"
    "github.com/datakaveri/dx-common-go/platform/config"
    httpx "github.com/datakaveri/dx-common-go/platform/http"
    "github.com/datakaveri/dx-common-go/platform/observability/metrics"
    "github.com/datakaveri/dx-common-go/platform/profile"

    plainshop "github.com/datakaveri/plain-shop-go"
)

// Config embeds the SDK's standard server, logging, database, and stack
// settings. Add any shop-specific settings beside config.Base as the app grows.
type Config struct {
    config.Base `mapstructure:",squash"`
}

func main() {
    bootstrap.Run(bootstrap.Spec[Config]{
        Name:    "plain-shop",
        Profile: profile.Plain(),
        Deps: func(*Config) bootstrap.Deps {
            return bootstrap.Deps{
                Migrations: bootstrap.Migrations(
                    plainshop.Migrations,
                    "migrations",
                    "schema_migrations_plain_shop",
                ),
            }
        },
        Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
            return httpx.NewRouter(httpx.RouterSpec{
                Base:    "/api",
                App:     app,
                Metrics: metrics.Handler(),
            }), nil
        },
    })
}
```

## 6. Inspect the stack and run it

First, validate your configuration without opening any connections using **`DX_BOOT_MODE=config-check`**:

```bash
go mod tidy
DX_BOOT_MODE=config-check go run ./cmd/server
```

The SDK prints the exact infrastructure plan it resolved from `profile.Plain()` and `config.yaml`:

```text
profile plain — plain JSON API on PostgreSQL
KIND       DRIVER                               CHOSEN BY  START WAVE  ALSO AVAILABLE
database   postgres (PostgreSQL)                profile    1
cache      off                                                         memory, redis (opt-in)
events     off                                                         memory, rabbitmq (opt-in)
storage    off                                                         memory, minio (opt-in), s3 (opt-in)
search     off                                                         memory, elasticsearch (opt-in)
identity   off                                                         oidc, keycloak
api        plain (plain JSON, RFC 9457 errors)  profile    1           envelope
logging    slog (built in)
telemetry  OpenTelemetry (built in)

plain-shop: config ok (DX_BOOT_MODE=config-check — not starting)
```

Now start the server for real:

```bash
go run ./cmd/server
```

In a second terminal, probe the built-in operational endpoints and verify the seeded rows in PostgreSQL:

```bash
# Liveness probe: is the process running?
curl -s http://localhost:8080/healthz/live

# Readiness probe: is PostgreSQL reachable right now?
curl -s http://localhost:8080/healthz/ready

# Prometheus metrics: automatic HTTP rate, error, and duration histograms
curl -s http://localhost:8080/metrics | grep -E "^http_server_" | head -n 5

# Inspect the seeded products directly inside the Postgres container
docker compose exec postgres psql -U shop -d shop -c "SELECT id, sku, name, price_cents, stock FROM products;"
```

Press `Ctrl+C` in the server terminal and watch the shutdown log: `bootstrap.Run` drains HTTP requests first and then
closes the PostgreSQL connection pool cleanly, exiting with code `0`.

## What the SDK just did for you

With 40 lines of `main.go`, you already have:

- YAML + environment-variable config loading and pre-flight validation;
- embedded SQL migrations tracked in `schema_migrations_plain_shop`, run before the HTTP listener opens;
- a tuned PostgreSQL connection pool wired automatically into `/healthz/ready`;
- structured `log/slog` output with boot timings;
- `/healthz/live`, `/healthz/ready`, and `/metrics`;
- panic recovery, request IDs, request timeouts, body size caps, CORS headers, and clean `SIGINT`/`SIGTERM` shutdown.

Next: [Part 3 — Catalog, Orders & Safe Inventory Transactions](03-inventory-and-orders.md).
