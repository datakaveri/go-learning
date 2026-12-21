---
title: "Next-gen SDK (dev-next)"
sidebar_label: "Next-gen SDK Home"
description: "Hands-on tutorials, enforcement labs, and Go engineering lessons for the next-gen dx-common-go SDK (dev-next), paired with links to the official SDK reference documentation."
---

# Next-gen SDK (`dev-next`)

:::note[Status: Complete on `dev-next` (promotion pending)]
All seven next-gen **SDK** (**Software Development Kit**) phases are complete on `dev-next`; promotion to `dev` and
`v1.0.0` tagging wait for team review and full end-to-end testing. Every lesson in this section teaches `dev-next`.
Lessons outside `/next` continue to teach `dev`.
:::

`dx-common-go` on `dev-next` gives teams **one consistent way** to build production Go services — hiding underlying
third-party libraries (`pgx`, `chi`, `go-redis`, `amqp091-go`, AWS SDK v2) behind small, vendor-neutral interfaces in
`platform/` and opt-in `drivers/*` modules.

- **This portal (`go-learning`)** is where you **learn by building**: step-by-step runnable tutorials, live enforcement
  labs, and deep-dive Go engineering lessons.
- **The official SDK documentation ([dx-common-go-docs](https://datakaveri.github.io/dx-common-go-docs/next/))** is the
  single source of truth for **SDK architecture, profile parameter references, response styles, public API contracts,
  and Architecture Decision Records (ADRs)**.

---

## Start here: choose your reading path

| If you are… | Follow this order |
|---|---|
| **New to `dev-next` and building a standalone Go API** | 1. [SDK Architecture (SDK docs)](https://datakaveri.github.io/dx-common-go-docs/next/architecture) → 2. [Tutorial 1: Plain E-Commerce API](plain-shop/01-overview.md) → 3. [Profiles Reference (SDK docs)](https://datakaveri.github.io/dx-common-go-docs/next/profiles) |
| **Building a Data Exchange (DX) microservice** | 1. [SDK Architecture (SDK docs)](https://datakaveri.github.io/dx-common-go-docs/next/architecture) → 2. [Tutorial 2: DX Dataset Vault](dx-datasets/01-overview.md) → 3. [Lint kit & analyzers](enforcement-kit.md) → 4. [Logging with `slog`](logging.md) |
| **Creating a custom project profile or adding a new driver** | 1. [SDK Architecture (SDK docs)](https://datakaveri.github.io/dx-common-go-docs/next/architecture) → 2. [Profiles Reference & Custom Guide (SDK docs)](https://datakaveri.github.io/dx-common-go-docs/next/profiles) → 3. [The stack internals](stack.md) |
| **Studying Go architecture & zero-breakage migration patterns** | 1. [Moving packages safely](moving-packages.md) → 2. [Keeping a list contract](list-contracts.md) → 3. [Keeping a library inside](library-boundaries.md) |

---

## 1. Hands-On Tutorials (Step-by-Step Production Apps)

Both tutorials are designed to be **hand-coded and run live** against real Docker containers (PostgreSQL, RabbitMQ,
Redis, MinIO) and tested end to end with a Go **CLI** (**Command-Line Interface**) client.

### Tutorial 1: Plain E-Commerce API (`profile.Plain()`)

Build a standalone e-commerce inventory and orders service with plain **JSON** (**JavaScript Object Notation**)
responses, standard **RFC 9457** errors, migrations, seed data, auth, async events, and read-through caching.

| Part | Covers |
|---|---|
| [1. Overview & Why an SDK?](plain-shop/01-overview.md) | What heavy lifting `dx-common-go` handles for you and how `plain-shop-go` is structured. |
| [2. Setup, Config & PostgreSQL](plain-shop/02-setup-and-database.md) | Bootstrapping `profile.Plain()`, `config.yaml`, embedded SQL migrations, and seed data. |
| [3. Inventory & Orders API](plain-shop/03-inventory-and-orders.md) | Typed HTTP handlers, `dxsql.NewRepo`, atomic stock decrement transactions, and RFC 9457 errors. |
| [4. JWT Auth & Keycloak](plain-shop/04-jwt-and-keycloak.md) | Role checks with `platform/security/identity`, local JWT tokens, and switching to Keycloak with zero code changes. |
| [5. RabbitMQ Events (`drivers/amqp`)](plain-shop/05-rabbitmq-events.md) | Why async events solve checkout fan-out, linking `drivers/amqp`, publishing orders, and background consumers. |
| [6. Redis Caching (`drivers/redis`)](plain-shop/06-redis-caching.md) | Read-through product caching with `drivers/redis`, automatic service key prefixes, and cache invalidation. |
| [7. Go Client & End-to-End Testing](plain-shop/07-client-and-testing.md) | Running the Go CLI buyer client against real containers and swapping to `STACK_CACHE=memory STACK_EVENTS=memory`. |

### Tutorial 2: DX Dataset Vault (`profile.DX()`)

Build a full Data Exchange service using `profile.DX()`, DX response envelopes, organisation isolation, object storage,
contract drift tests, and hands-on enforcement labs.

| Part | Covers |
|---|---|
| [1. Overview & DX Concepts](dx-datasets/01-overview.md) | Data Exchange building blocks in plain words (URNs, envelopes, roles, organisations, audit trails). |
| [2. Setup & DX Envelopes](dx-datasets/02-setup-and-dx-envelopes.md) | Booting `profile.DX()`, `{type, title, result}` envelopes, `httpx.WithURNs(...)`, and `urn:dx` errors. |
| [3. DX Identity & Org Isolation](dx-datasets/03-dx-identity-and-orgs.md) | `stack.identity: dx`, `dxaccess` provider/consumer/admin role guards, and tenant-scoped SQL queries. |
| [4. List Contracts & Paging](dx-datasets/04-list-contracts-and-paging.md) | Strict `platform/paging` and `platform/filter` allowlists, deterministic sort orders, and `paginationInfo`. |
| [5. MinIO / S3 File Storage (`drivers/s3`)](dx-datasets/05-minio-file-storage.md) | Streaming dataset uploads/downloads behind `storage.Store` with `drivers/s3` (`s3.MinIO`) and fail-fast bucket checks. |
| [6. OpenAPI Drift & Audit (`drivers/amqp`)](dx-datasets/06-openapi-and-audit.md) | OpenAPI 3.0 + `x-dx-authz` specs, `drift.AssertNoDrift` unit tests, and RabbitMQ auditing via `platform/audit`. |
| [7. Enforcement Kit Hands-On Lab](dx-datasets/07-enforcement-kit-hands-on.md) | Practical step-by-step lab: what is allowed vs forbidden, deliberately breaking rules, and watching `golangci-lint` + `dx vet` catch each violation. |
| [8. Go Client & End-to-End Testing](dx-datasets/08-client-and-testing.md) | End-to-end verification against Docker PostgreSQL, MinIO, and RabbitMQ plus in-memory laptop mode. |

---

## 2. Core Concepts & Go Internals

Learn the Go idioms and runtime mechanisms that power `dx-common-go`.

| Lesson | What you will learn |
|---|---|
| [The stack and profiles (Go internals)](stack.md) | How `platform/stack` works under the hood in Go: drivers as structs of functions, immutable map cloning, panic-to-error generic accessors (`bootstrap.Use`), parallel wave startup, and why heavy drivers live outside core. |
| [Logging with `slog`](logging.md) | Standard library `log/slog` front-end/back-end design, automatic request/trace context correlation, log levels, secret redaction, and testing. |
| [Lint kit and analyzers](enforcement-kit.md) | How the SDK enforces one way to do each thing: shared `.golangci.yml` via `dx lint config`, legacy ratchets, and custom `dx vet` type-checked analyzers. |

---

## 3. Engineering Case Studies (How `dev-next` Was Built Safely)

Deep-dive Go lessons drawn directly from migrating `dx-common-go` and the DX service fleet without breaking existing
API contracts.

| Case study | Go techniques covered |
|---|---|
| [Moving a package without breaking its users](moving-packages.md) | Moving legacy trees behind `internal/`, Go type aliases (`type X = Y`), generated forwarding shims, and wire-level byte parity tests. |
| [Changing the parser, keeping the contract](list-contracts.md) | Migrating `dx-user-go` list endpoints without breaking clients: parameter aliases, ignored legacy params, service-owned filters, stable sort orders, and DB parity tests. |
| [Keeping a library out of your callers' code](library-boundaries.md) | Isolating an OpenAPI validation library inside the SDK by translating third-party errors into SDK types and depending on small interfaces. |

---

## 4. Official SDK Reference Documentation (`dx-common-go-docs`)

When you want exact API references, parameter tables, or Architecture Decision Records (ADRs), jump directly to the
official `dx-common-go-docs` site:

| Reference page (`dx-common-go-docs`) | What it covers |
|---|---|
| [SDK Architecture (`platform/` vs `drivers/` & `L0`–`L3` map)](https://datakaveri.github.io/dx-common-go-docs/next/architecture) | Four-layer core (`L0`–`L3`), why `platform/` stays flat, exact package-by-package ASCII dependency diagram, dependency inversion walkthrough, measured binary sizes, and the 7 rules for adding future drivers. |
| [Profiles: Complete Parameter Reference & Custom Guide](https://datakaveri.github.io/dx-common-go-docs/next/profiles) | Every field and method on `stack.Kind`, `stack.Profile`, `stack.Driver`, `stack.Unit`, `stack.Env`, `style.Config`, `config.yaml` `stack:` switches, `bootstrap.Spec`/`App`, plus two step-by-step custom profile walkthroughs. |
| [Bootstrap Lifecycle, Workers, TLS & Shutdown](https://datakaveri.github.io/dx-common-go-docs/next/bootstrap-operations) | Startup stages, `DX_BOOT_MODE` (`serve` / `config-check` / `migrate-only`), `App.Go` vs `App.Background`, hot-reloading TLS/mTLS, and the 3-phase shutdown budget. |
| [HTTP Handlers, Routing, Streaming & Errors](https://datakaveri.github.io/dx-common-go-docs/next/http-handlers) | `httpx.NewRouter`, `Handle`/`HandleVoid`/`HandleRaw`, `Streaming()`, route security decorators, `platform/errors`, and `ForwardSubject`. |
| [Database, Transactions, Migrations & Coordination](https://datakaveri.github.io/dx-common-go-docs/next/database) | `dxsql.Repo[T]`, `sqlc`, `Do`/`DoRetry`/`AfterCommit`, `schema_mode`, `platform/idempotency`, `platform/lease`, and `platform/schedule`. |
| [Events, Queues, Audit & Email](https://datakaveri.github.io/dx-common-go-docs/next/events-and-queues) | Choosing `events.Bus` vs `events.Outbox` vs `drivers/amqp/queue`, plus `platform/audit` and `platform/email`. |
| [Identity, Delegation, Workload Auth & gRPC](https://datakaveri.github.io/dx-common-go-docs/next/security-and-grpc) | `identity.Subject`, `*profile.DXAuth`, workload verification/issuing, `dxappid`, and `platform/grpc/{client,server}`. |
| [The `dx` CLI Reference](https://datakaveri.github.io/dx-common-go-docs/next/dx-cli) | All 5 developer CLI commands (`dx stack`, `dx lint config`, `dx vet`, `dx new migration`, `dx sqlc init`). |
| [Testing & `dxtest` Guide](https://datakaveri.github.io/dx-common-go-docs/next/testing) | In-memory stack testing, `logtest`, Docker testcontainers (`dxtest/containers`, `dxtest/keycloak`), and driver conformance suites (`storagetest`, `searchtest`). |
| [The Stack Overview](https://datakaveri.github.io/dx-common-go-docs/next/stack) | Concise reference for stack switches, `DX_BOOT_MODE=config-check`, opt-in driver blocks, and the P3DX external profile example. |
| [Response Styles (`plain`, `envelope`, `dx`)](https://datakaveri.github.io/dx-common-go-docs/next/response-styles) | Wire-level JSON success and error shapes across all three response formats. |
| [Enforcement Kit Reference](https://datakaveri.github.io/dx-common-go-docs/next/enforcement-kit) | Authoritative lint kit setup, banned imports, ratchet rules, and `dx vet` analyzers. |
| [OpenAPI Documents & Request Checks](https://datakaveri.github.io/dx-common-go-docs/next/openapi) | Serving Swagger UI, request validation, and `AssertNoDrift` manifest checks. |
| [Public API Seal & Escape Hatches](https://datakaveri.github.io/dx-common-go-docs/next/public-api) | How `scripts/apiguard.sh` keeps third-party vendor types out of exported `platform/` APIs. |
| [Roadmap & `v1.0.0` Promotion Checklist](https://datakaveri.github.io/dx-common-go-docs/next/roadmap) | Phases 0–7 status and the multi-module `v1.0.0` release checklist. |

---

## 5. Branch Lifecycle & What Replaces `dev` Lessons

`dev` is merged into `dev-next` regularly, and `dev-next` promotes back to `dev` in one reviewed step when the fleet is
ready:

~~~mermaid
flowchart LR
  F["feature branches<br/>(feat/…)"] -->|pull request| N["dev-next<br/>next-gen SDK + adopting services"]
  D["dev<br/>what every team builds on"] -->|"regular sync"| N
  N -.->|"promotion, once"| D
~~~

When `dev-next` promotes to `dev`, these lessons supersede the older `dev` pages:

| `dev-next` lesson | Supersedes on `dev` |
|---|---|
| [The stack and profiles](stack.md) & [Profiles Reference (SDK docs)](https://datakaveri.github.io/dx-common-go-docs/next/profiles) | [Bootstrap, configuration, HTTP, and gRPC](../new-service/02-bootstrap-transports.md) (`bootstrap.Deps`) |
| [Logging with `slog`](logging.md) | [Structured logging](../module-2-intermediate/05-logging.md) (`zap`) |
