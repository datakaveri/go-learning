---
title: "Plain Shop Tutorial — 1. Overview & Why an SDK?"
sidebar_label: "1. Overview & Why an SDK?"
description: Build a production-grade plain JSON e-commerce API on PostgreSQL, JWT/Keycloak, RabbitMQ, and Redis step by step using dx-common-go (dev-next).
---

# Build a Plain E-Commerce API: Overview & Why an SDK?

:::note[Next-gen SDK (`dev-next`)]
This tutorial uses the **`dev-next`** branch of `dx-common-go`. All seven next-gen SDK phases are complete on
`dev-next`, while promotion to `dev` and `v1.0.0` tagging wait for team review and full testing. Until `v1.0.0` is
tagged, `go.mod` points to your local `dx-common-go` checkout with `replace` lines, which you remove once `v1.0.0` is
published. See [What is dev-next?](../index.md).
:::

Building a Go HTTP **API** (Application Programming Interface — a server that programs call over HTTP) is easy on day
one: twenty lines of `net/http` and you have an endpoint. Turning that toy server into a **production-grade service**
is where weeks disappear: reading configuration safely, pooling database connections, running SQL schema migrations,
verifying login tokens, enforcing roles, logging every request with a correlation ID, exposing health and metric
endpoints, talking to a message broker without dropping events, and shutting down cleanly without cutting off active
requests.

An **SDK** (Software Development Kit — a shared library of ready-made building blocks) exists so you write your
business logic once and let tested platform code handle that heavy lifting consistently across every service.

This is the first of two step-by-step tutorials:

1. **This tutorial — Plain Application (`profile.Plain()`):** A standalone e-commerce backend with standard plain JSON
   responses, standard HTTP error bodies (**RFC 9457** Problem Details), PostgreSQL inventory, **JWT** (JSON Web Token)
   authentication with **Keycloak**, **RabbitMQ** asynchronous events, and **Redis** product caching — with zero Data
   Exchange-specific conventions.
2. **[Tutorial 2 — DX Platform Service (`profile.DX()`)](../dx-datasets/01-overview.md):** How a Data Exchange service
   uses the same SDK with DX envelopes, `urn:dx` errors, organisation isolation, MinIO/S3 file exchange, OpenAPI drift
   guards, and DX audit records.

## What we are building: Plain Shop

We will build **Plain Shop**, a small e-commerce backend and a Go **CLI** (Command-Line Interface) client that tests it
end to end without needing a browser UI:

- **Browse products** (`GET /api/products`, `GET /api/products/{id}`): public endpoints seeded from SQL migration files.
- **Manage inventory** (`POST /api/products`, `PATCH /api/products/{id}/stock`): protected endpoints restricted to
  callers with the `admin` role.
- **Place and view orders** (`POST /api/orders`, `GET /api/orders`, `GET /api/orders/{id}`): protected endpoints for
  signed-in shoppers, using a PostgreSQL transaction with row locking so two simultaneous buyers can never oversell
  stock.
- **Asynchronous fulfillment** (`order.placed` event on RabbitMQ): after an order commits in PostgreSQL, a background
  consumer receives the event, logs the receipt/fulfillment step, and moves the order status from `placed` to
  `confirmed`.
- **Fast catalog reads** (`GET /api/products/{id}` cached in Redis): hot product pages are served from Redis with
  singleflight stampede protection and invalidated automatically after any order or restock commits.

~~~mermaid
flowchart LR
    C["Go CLI Client<br/>(cmd/client)"] -->|"1. Fetch JWT"| A["JWT Issuer<br/>(cmd/devauth or Keycloak)"]
    C -->|"2. HTTP JSON<br/>Authorization: Bearer &lt;JWT&gt;"| S["Plain Shop Server<br/>(cmd/server · profile.Plain)"]
    S -->|"JWKS public keys"| A
    S -->|"3a. Cache-aside reads<br/>&amp; post-commit invalidation"| K[("Redis 7<br/>plain-shop:products:*")]
    S -->|"3b. Atomic transaction<br/>(lock stock + insert order)"| P[("PostgreSQL 16<br/>products &amp; orders")]
    S -->|"4. AfterCommit publish<br/>order.placed"| R[("RabbitMQ 3.13<br/>plain-shop exchange")]
    R -->|"5. Async consumer<br/>fulfillment group"| S
~~~

## What the SDK handles for you

Before writing a single line of code, compare what you would normally wire by hand against what `dx-common-go` handles
for you automatically:

| Production concern | Hand-built Go service | With `dx-common-go` (`dev-next`) |
|---|---|---|
| **Configuration** | Parse YAML files, override with environment variables, validate missing keys, fail at runtime on typos. | Embed `config.Base` once. Every YAML key automatically maps to `UPPER_SNAKE_CASE` environment variables and validates at boot (`DX_BOOT_MODE=config-check`). |
| **Structured logging** | Pick a logging library, wire request IDs through middleware, redact secrets manually. | Built-in `log/slog` (`app.Logger`). Every log line automatically carries `request_id`, `user_id`, or event `topic`/`group`/`event_id`, with secret redaction. |
| **PostgreSQL pool & migrations** | Configure `pgxpool`, open a separate migration connection, map driver errors to HTTP status codes. | `profile.Plain()` opens and pools PostgreSQL, runs embedded SQL migrations before serving traffic, and maps missing rows to `404` and constraint errors cleanly. |
| **Transactions & race safety** | Pass `*pgx.Tx` through every service and repository signature; manage rollback on panic manually. | `app.Transactions().Do(ctx, ...)` carries the transaction on `ctx`. `dxsql.AfterCommit` guarantees events only publish after `COMMIT` succeeds. |
| **HTTP router & middleware** | Wire CORS, panic recovery, request timeouts, body size caps, JSON decoding, error formatting, health probes, and Prometheus metrics. | `httpx.NewRouter` installs all of them by default and exposes `/healthz/live`, `/healthz/ready`, and `/metrics`. Typed handlers (`func(ctx, Req) (Res, error)`) remove manual JSON plumbing. |
| **JWT & Keycloak auth** | Fetch and cache **JWKS** (JSON Web Key Set) keys, pin `RS256`, verify `iss`/`aud`/`exp`, write `401`/`403` middleware, copy user extraction in every handler. | Enable `stack.identity: oidc` or `keycloak` in `config.yaml`. Embed `httpx.Actor` in a request struct for guaranteed caller identity, and mark admin routes with `httpx.Roles("admin")`. |
| **RabbitMQ events** | Manage reconnect loops, publisher confirms, exchange/queue declarations, JSON envelopes, retries, and dead-letter queues. | Opt into `drivers/amqp`, declare `events.NewTopic[T]`, call `Publish` and `Subscribe`. Flip `STACK_EVENTS=memory` to run the same binary without RabbitMQ during tests. |
| **Redis caching** | Manage key prefixes, JSON serialization, cache stampedes on cold keys, fallback on Redis outages, and readiness probes. | Opt into `drivers/redis`, call `cache.GetOrLoad` on a namespaced scope with built-in singleflight collapse. Flip `STACK_CACHE=memory` for zero-container tests. |
| **Graceful shutdown** | Catch OS signals (`SIGINT`/`SIGTERM`), drain in-flight HTTP requests, stop consumers, then close DB/broker connections in the right order. | `bootstrap.Run` handles the complete shutdown sequence in reverse startup order automatically. |
| **Minimal dependency footprint** | Pull one monolithic SDK that drags AWS, Redis, and Elasticsearch into `go.mod`. | Core `dx-common-go` is lean. Heavy infrastructure drivers live in opt-in modules (`drivers/amqp`, `drivers/redis`, `drivers/s3`, `drivers/elastic`). Plain Shop imports only core + `drivers/amqp` + `drivers/redis` (zero AWS or Elasticsearch). See [SDK Architecture (`dx-common-go-docs`)](https://datakaveri.github.io/dx-common-go-docs/next/architecture). |

## How this tutorial progresses

We will **not** dump every piece of infrastructure on you in chapter one. Instead, we introduce each tool only when a
real problem asks for it:

1. **Overview & Why an SDK?** (this page)
2. **[Setup, PostgreSQL & Seed Migrations](02-setup-and-database.md):** Boot a working server with only PostgreSQL,
   create tables, and seed starter products.
3. **[Catalog, Orders & Safe Inventory Transactions](03-inventory-and-orders.md):** Build the JSON endpoints and stop
   concurrent buyers from overselling stock.
4. **[JWT Authentication & Integrating Keycloak](04-jwt-and-keycloak.md):** Lock down orders and admin actions with
   **JWT** tokens first using a tiny local issuer, then swap to real **Keycloak** with zero Go code changes.
5. **[Why RabbitMQ? Asynchronous Order Events](05-rabbitmq-events.md):** See what breaks when checkout does too much
   synchronously, then add RabbitMQ with `drivers/amqp` and `dxsql.AfterCommit`.
6. **[Why Redis? Caching Hot Product Reads](06-redis-caching.md):** Handle read-heavy product pages without hammering
   PostgreSQL using `drivers/redis`, `cache.GetOrLoad`, and post-commit cache invalidation.
7. **[Go CLI Client & End-to-End Testing](07-client-and-testing.md):** Build a simple Go client to order products,
   verify every live check across PostgreSQL, JWT/Keycloak, RabbitMQ, and Redis, inspect structured logs and metrics,
   and run fast unit tests.

## Prerequisites & reference code

You need:

- **Go 1.26** or newer (`go version`)
- **Docker** with Docker Compose (`docker compose version`)
- A local clone of `dx-common-go` checked out on the `dev-next` branch

Every file shown in this tutorial is also compiled and tested in this repository under
`examples/plain-shop-go/`. You can type each file by hand as you read (recommended) and compare against the finished
code whenever you want.

Next: [Part 2 — Setup, PostgreSQL & Seed Migrations](02-setup-and-database.md).
