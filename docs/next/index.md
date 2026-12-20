---
title: "Next-gen SDK (dev-next)"
sidebar_label: "Next-gen SDK Home"
description: "Complete index and reading paths for the next-gen dx-common-go SDK (dev-next): architecture, profiles reference, hands-on Plain and DX tutorials, enforcement kit, logging, and engineering case studies."
---

# Next-gen SDK (`dev-next`)

:::note[Status: Complete on `dev-next` (promotion pending)]
All seven next-gen **SDK** (**Software Development Kit**) phases are complete on `dev-next`; promotion to `dev` and
`v1.0.0` tagging wait for team review and full end-to-end testing. Every lesson in this section documents `dev-next`.
Lessons outside `/next` continue to teach `dev`.
:::

`dx-common-go` on `dev-next` gives teams **one consistent way** to build production Go services — hiding underlying
third-party libraries (`pgx`, `chi`, `go-redis`, `amqp091-go`, AWS SDK v2) behind small, vendor-neutral interfaces in
`platform/` and opt-in `drivers/*` modules. It serves two audiences from the exact same SDK:

- **Standalone Go services** (`profile.Plain()`): plain **JSON** (**JavaScript Object Notation**) responses, standard
  **RFC 9457** errors, PostgreSQL, and zero Data Exchange coupling.
- **Data Exchange (DX) services** (`profile.DX()`): the fleet's `{type, title, result, paginationInfo}` envelope,
  `urn:dx` error codes, DX gateway/Keycloak identity, and OpenAPI drift checks.
- **External platforms** (custom profiles): compose your own reusable profile on top of `profile.Plain()` or a blank
  `stack.NewProfile(...)` without modifying `dx-common-go`.

---

## Start here: choose your reading path

| If you are… | Follow this order |
|---|---|
| **New to `dev-next` and building a standalone Go API** | 1. [SDK Architecture](sdk-architecture.md) → 2. [Tutorial 1: Plain E-Commerce API](plain-shop/01-overview.md) → 3. [Profiles Guide](profiles.md) |
| **Building a Data Exchange (DX) microservice** | 1. [SDK Architecture](sdk-architecture.md) → 2. [Tutorial 2: DX Dataset Vault](dx-datasets/01-overview.md) → 3. [Lint kit & analyzers](enforcement-kit.md) → 4. [Logging with `slog`](logging.md) |
| **Creating a custom project profile or adding a new driver** | 1. [SDK Architecture](sdk-architecture.md) → 2. [Profiles: Parameter Reference & Custom Guide](profiles.md) → 3. [The stack internals](stack.md) |
| **Studying Go architecture & zero-breakage migration patterns** | 1. [Moving packages safely](moving-packages.md) → 2. [Keeping a list contract](list-contracts.md) → 3. [Keeping a library inside](library-boundaries.md) |

---

## 1. Architecture, Profiles & Core Concepts

Start here to understand how the SDK is layered, how `platform/` interfaces connect to opt-in `drivers/*` modules, and
how every profile, logging, and enforcement switch works.

| Topic | What you will learn |
|---|---|
| [SDK Architecture: Layers, `platform/` vs `drivers/`, and Adding New Drivers](sdk-architecture.md) | The four-layer core (`L0`–`L3`), dependency inversion between `platform/` ports and `drivers/*` modules, what splitting drivers changed, measured binary sizes (33 MB vs 66 MB), and the 7 rules for adding future drivers. |
| [Profiles: Complete Parameter Reference & Custom Profile Guide](profiles.md) | Exhaustive reference for every `stack.Kind`, `stack.Profile` method, `stack.Driver` / `Unit` / `Env` field, built-in & opt-in driver, `api:` envelope parameter, `config.yaml` `stack:` switch, and two beginner walkthroughs to create and initialize a custom profile from scratch. |
| [The stack and profiles (Go internals)](stack.md) | How `platform/stack` works under the hood in Go: drivers as structs of functions, immutable map cloning, panic-to-error generic accessors (`bootstrap.Use`), parallel wave startup, and why heavy drivers live outside core. |
| [Logging with `slog`](logging.md) | Standard library `log/slog` front-end/back-end design, automatic request/trace context correlation, log levels, secret redaction, and testing. |
| [Lint kit and analyzers](enforcement-kit.md) | How the SDK enforces one way to do each thing: shared `.golangci.yml` via `dx lint config`, legacy ratchets, and custom `dx vet` type-checked analyzers. |

---

## 2. Hands-On Tutorials (Step-by-Step Production Apps)

Both tutorials are designed to be **hand-coded and run live** against real Docker containers (PostgreSQL, RabbitMQ,
Redis, MinIO) and tested end to end with a Go **CLI** (**Command-Line Interface**) client.

### Tutorial 1: Plain E-Commerce API (`profile.Plain()`)

Build a standalone e-commerce inventory and orders service with plain JSON responses, migrations, seed data, auth,
async events, and read-through caching.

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

## 3. Engineering Case Studies (How `dev-next` Was Built Safely)

Deep-dive Go lessons drawn directly from migrating `dx-common-go` and the DX service fleet without breaking existing
API contracts.

| Case study | Go techniques covered |
|---|---|
| [Moving a package without breaking its users](moving-packages.md) | Moving legacy trees behind `internal/`, Go type aliases (`type X = Y`), generated forwarding shims, and wire-level byte parity tests. |
| [Changing the parser, keeping the contract](list-contracts.md) | Migrating `dx-user-go` list endpoints without breaking clients: parameter aliases, ignored legacy params, service-owned filters, stable sort orders, and DB parity tests. |
| [Keeping a library out of your callers' code](library-boundaries.md) | Isolating an OpenAPI validation library inside the SDK by translating third-party errors into SDK types and depending on small interfaces. |

---

## 4. Branch Lifecycle & What Replaces `dev` Lessons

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
| [Profiles Guide](profiles.md) & [The stack and profiles](stack.md) | [Bootstrap, configuration, HTTP, and gRPC](../new-service/02-bootstrap-transports.md) (`bootstrap.Deps`) |
| [Logging with `slog`](logging.md) | [Structured logging](../module-2-intermediate/05-logging.md) (`zap`) |

For concise API specifications, Architecture Decision Records (ADRs), and the release roadmap, see the companion
reference site: [dx-common-go-docs (Next-gen SDK)](https://datakaveri.github.io/dx-common-go-docs/next/).
