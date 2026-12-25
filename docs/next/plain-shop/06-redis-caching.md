---
title: "Plain Shop Tutorial — 6. Why Redis? Caching Hot Product Reads"
sidebar_label: "6. Why Redis? Product Caching"
description: Solve read-heavy catalog load with Redis caching via drivers/redis, cache.GetOrLoad stampede protection, and safe post-commit invalidation.
---

# Why Redis? Caching Hot Product Reads

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status, or read
[SDK Architecture](https://datakaveri.github.io/dx-common-go-docs/next/architecture) and
[The Stack](https://datakaveri.github.io/dx-common-go-docs/next/stack) in `dx-common-go-docs` for how `drivers/redis`
plugs into `platform/cache.Cache`.
:::

Just as we waited for a real business problem before introducing RabbitMQ, let's wait for a real problem before
introducing **Redis** (an in-memory key-value data store used as a fast shared **cache** across one or more API
servers).

## 1. The business problem: reads outnumber writes 100 to 1

Think about how real shoppers use an e-commerce store. For every single person who clicks **Buy** (`POST /api/orders`),
dozens or hundreds of shoppers open the product page (`GET /api/products/prod-keyboard`) to check the price and stock.

During a flash sale or promotion, thousands of identical `SELECT ... FROM products WHERE id = 'prod-keyboard'` queries
hit PostgreSQL every second — burning the exact database connections and CPU that your checkout transactions need.

Putting **Redis** in front of `GetProduct` solves this cleanly with the **cache-aside** pattern:

~~~mermaid
flowchart LR
    R["GET /api/products/prod-keyboard"] --> C{"In Redis?<br/>plain-shop:products:prod-keyboard"}
    C -->|"Hit (~0.7 ms)"| OUT["Return JSON immediately<br/>(PostgreSQL untouched)"]
    C -->|"Miss"| SF["Singleflight collapse<br/>(1 DB query for N concurrent callers)"]
    SF --> DB[("PostgreSQL")]
    DB --> SET["Store in Redis<br/>(TTL = 60s)"] --> OUT
~~~

### Why hand-rolling Redis caching goes wrong

Writing a Redis wrapper by hand looks easy until production traffic hits three classic traps:

1. **Cache stampede (thundering herd):** When a popular product's **TTL** (Time To Live — how long a cached item stays
   fresh before expiring) runs out, 500 shoppers arriving at the same millisecond all see a cache miss and hammer
   PostgreSQL with 500 identical queries at once.
2. **Stale inventory after writes:** Alice buys 2 keyboards (stock drops `15 -> 13`), or an admin restocks `+10`, but
   Redis keeps serving the old `stock: 15` until the TTL expires.
3. **Cache outage becomes a store outage:** A naive handler returns `500 Internal Server Error` whenever Redis blinks,
   even though PostgreSQL is healthy and has the data.

`dx-common-go`'s `platform/cache` package solves all three for you out of the box:

- **`cache.GetOrLoad`** uses **singleflight** to collapse concurrent misses for the same key into **one** PostgreSQL
  query, never caches database errors, and automatically falls back to PostgreSQL if Redis is temporarily unreachable.
- **Scoped namespaces** (`app.Cache().Namespace("products").TTL(time.Minute)`) automatically prefix every key with your
  service name (`plain-shop:products:<id>`) so multiple services sharing one Redis instance never collide.
- **`dxsql.AfterCommit`** lets you delete (`invalidate`) the cached key **only after** `PlaceOrder` or `Restock`
  commits in PostgreSQL, so the next read fetches the exact updated stock immediately.

## 2. Add Redis to Docker and opt into `drivers/redis`

### Step A: Add Redis 7 to `compose.yaml`

We map container port `6379` to host port `6380` so it does not clash with any local Redis you may already have
installed:

```yaml title="compose.yaml (adding Redis 7)"
  redis:
    image: redis:7-alpine
    ports:
      - "6380:6379"
    healthcheck:
      test: ["CMD", "redis-cli", "ping"]
      interval: 5s
      timeout: 3s
      retries: 10
```

Bring Redis up alongside PostgreSQL and RabbitMQ:

```bash
docker compose up -d --wait
```

### Step B: Opt into the `drivers/redis` nested module

Just like `drivers/amqp`, the Redis driver lives in its own opt-in Go module so services that do not need Redis never
pull `go-redis` into their `go.mod`. Add `drivers/redis` with `go get`:

```bash
# Pull drivers/redis from GitHub (dev-next today, or @v1.0.0 once tagged):
go get github.com/datakaveri/dx-common-go/drivers/redis@dev-next
```

<details>
<summary>Optional side note: working offline against a local <code>dx-common-go</code> checkout</summary>

Even if core `dx-common-go` uses a local `replace`, `go get` above works fine whenever `drivers/redis` has no
unreleased local changes. If you are offline or developing against local edits inside `drivers/redis`, point it at your
local checkout instead:

```bash
go mod edit -require=github.com/datakaveri/dx-common-go/drivers/redis@v0.0.0
go mod edit -replace=github.com/datakaveri/dx-common-go/drivers/redis=../../../cdpg-claude/dx-common-go/drivers/redis
go mod tidy
```

</details>

Notice that AWS SDK (`drivers/s3`) and Elasticsearch (`drivers/elastic`) are **still** completely absent from `go.mod`.

### Step C: Enable `cache: redis` in `config.yaml`

Keep your existing `identity:` and `events:` settings and add `cache: redis` plus the `redis:` block:

```yaml title="config.yaml (enabling Redis)"
stack:
  identity: keycloak # (or oidc if you are still using cmd/devauth)
  events: rabbitmq
  cache: redis

redis:
  addr: localhost:6380
```

## 3. Cache reads with `cache.GetOrLoad` and invalidate after commit

Update `internal/shop/service.go` to accept a `cache.Scope` (an SDK interface — never a Redis client type!):

```go title="internal/shop/service.go (cache-aside read + post-commit invalidation)"
// GetProduct returns one product by ID using cache-aside (Redis in production,
// in-memory in tests). Concurrent misses for the same product collapse into a
// single PostgreSQL query via singleflight inside cache.GetOrLoad.
func (s *Service) GetProduct(ctx context.Context, id string) (Product, error) {
    return cache.GetOrLoad(ctx, s.productCache, id, func(ctx context.Context) (Product, error) {
        return s.products.Get(ctx, id)
    })
}
```

Then, inside both `PlaceOrder` and `Restock`, call `s.invalidateProductCache(ctx, product.ID)` inside
`dxsql.AfterCommit` — **never** before commit:

```go title="internal/shop/service.go (safe invalidation helper)"
// Inside PlaceOrder's and Restock's dxsql.AfterCommit callback:
s.invalidateProductCache(ctx, product.ID)

// invalidateProductCache drops one product's cached entry on best effort. A
// cache delete failure is logged rather than failing an already-committed write
// because the entry's short TTL still bounds staleness.
func (s *Service) invalidateProductCache(ctx context.Context, productID string) {
    if s.productCache == nil {
        return
    }
    if err := s.productCache.Delete(ctx, productID); err != nil {
        s.log.WarnContext(ctx, "failed to invalidate product cache",
            slog.String("product_id", productID),
            dxlog.Err(err),
        )
    }
}
```

Why delete the key instead of writing the new struct into Redis? Because **delete-after-commit** cannot race with
concurrent updates to leave an older stock count pinned in Redis; the very next `GET /api/products/{id}` reloads the
single source of truth from PostgreSQL.

## 4. Wire `redisdriver.Redis` in `cmd/server/main.go`

Add `redisdriver.Redis` to the profile and create the scoped cache in `Wire`:

```go title="cmd/server/main.go (complete final server)"
package main

import (
    "context"
    "net/http"
    "time"

    "github.com/datakaveri/dx-common-go/drivers/amqp"
    redisdriver "github.com/datakaveri/dx-common-go/drivers/redis"
    "github.com/datakaveri/dx-common-go/platform/bootstrap"
    "github.com/datakaveri/dx-common-go/platform/config"
    httpx "github.com/datakaveri/dx-common-go/platform/http"
    "github.com/datakaveri/dx-common-go/platform/observability/metrics"
    "github.com/datakaveri/dx-common-go/platform/profile"

    plainshop "github.com/datakaveri/plain-shop-go"
    "github.com/datakaveri/plain-shop-go/internal/shop"
)

type Config struct {
    config.Base `mapstructure:",squash"`
}

func main() {
    bootstrap.Run(bootstrap.Spec[Config]{
        Name:    "plain-shop",
        Profile: profile.Plain().With(amqp.RabbitMQ, redisdriver.Redis),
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
            // Namespace keys under "plain-shop:products:<id>" with a 60s TTL.
            productCache := app.Cache().Namespace("products").TTL(time.Minute)

            svc := shop.NewService(
                app.Database(),
                app.Transactions(),
                productCache,
                app.Events(),
                app.Logger,
            )

            if err := shop.OrderPlacedTopic.Subscribe(
                app.Events(),
                "fulfillment",
                svc.HandleOrderPlaced,
            ); err != nil {
                return nil, err
            }

            handler := shop.NewHandler(svc)
            return httpx.NewRouter(
                httpx.RouterSpec{
                    Base:    "/api",
                    App:     app,
                    Metrics: metrics.Handler(),
                },
                handler.Routes()...,
            ), nil
        },
    })
}
```

## 5. Verify the cache in action

Run `DX_BOOT_MODE=config-check go run ./cmd/server` and notice `cache: redis` joins the plan automatically:

```text
KIND       DRIVER                               CHOSEN BY  START WAVE  ALSO AVAILABLE
database   postgres (PostgreSQL)                profile    1
cache      redis (Redis)                        config     1           memory
events     rabbitmq (RabbitMQ)                  config     1           memory
...
```

When the server is running, read a product twice and inspect Redis directly:

```bash
curl -s http://localhost:8080/api/products/prod-keyboard >/dev/null
curl -s http://localhost:8080/api/products/prod-keyboard >/dev/null

# See the namespaced key, its remaining TTL (seconds), and cached JSON
docker compose exec redis redis-cli KEYS "plain-shop:*"
# plain-shop:products:prod-keyboard

docker compose exec redis redis-cli TTL "plain-shop:products:prod-keyboard"
# 60
```

In your server request logs, you can literally watch the speedup between the cache miss and the Redis hit:

```text
method=GET path=/api/products/prod-keyboard status=200 duration_ms=8.4   # miss -> PostgreSQL
method=GET path=/api/products/prod-keyboard status=200 duration_ms=0.7   # hit  -> Redis (~12x faster)
```

### Zero-container swap: `STACK_CACHE=memory`

Just like `STACK_EVENTS=memory`, you can run the exact same binary with **neither** Redis nor RabbitMQ running:

```bash
STACK_CACHE=memory STACK_EVENTS=memory go run ./cmd/server
```

And if you want your production API to start even when Redis is down (treating caching as optional), write one line in
`config.yaml`:

```yaml
stack:
  cache: {use: redis, optional: true}
```

Next: let's tie PostgreSQL, JWT/Keycloak, RabbitMQ, and Redis together and test the entire stack with our Go client in
[Part 7 — Go CLI Client & End-to-End Testing](07-client-and-testing.md).
