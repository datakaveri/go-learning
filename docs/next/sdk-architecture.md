---
title: "SDK Architecture: Layers, platform/ vs drivers/, and Adding New Drivers"
sidebar_label: "SDK Architecture"
description: "How dx-common-go (dev-next) is layered (L0-L3), how opt-in drivers/* modules implement platform/ interfaces without leaking vendor dependencies, what splitting drivers changed, and the rules for adding new drivers."
---

# SDK Architecture: How `dx-common-go` Is Built

:::note[Next-gen SDK (`dev-next`)]
This page describes the architecture of `dx-common-go` on **`dev-next`** (all seven phases complete; promotion to `dev`
and `v1.0.0` tagging pending). See [What is dev-next?](index.md).
:::

When you open `dx-common-go`, two top-level trees stand out: **`platform/`** and **`drivers/`**. Understanding how they
are layered — and how a driver plugs into a `platform/` interface without your business code ever knowing which vendor
library is underneath — explains why the SDK stays lean, testable, and safe to evolve across dozens of services.

## 1. The four-layer architecture (`L0` to `L3`)

`dx-common-go` is organized into four strict layers inside the core module, plus opt-in driver modules outside the
core. A package in a given layer may only import packages in its own layer or layers **below** it — never above.

~~~mermaid
flowchart TB
    SVC["Your Service Code<br/>(internal/shop, internal/datasets — business logic &amp; typed handlers)<br/>Imports ONLY Go stdlib + platform/"]

    subgraph CORE ["Core Module: github.com/datakaveri/dx-common-go"]
        L3["L3 · Composition Root &amp; Profiles<br/>platform/bootstrap · platform/profile (Plain, DX)"]
        L2["L2 · Transports &amp; Cross-Cutting Edge<br/>platform/http · platform/grpc · platform/audit · platform/email · platform/stack"]
        L1["L1 · Capability Interfaces (Ports)<br/>platform/database/sql · platform/cache · platform/events · platform/storage · platform/search · health · workload"]
        L0["L0 · Foundation Primitives<br/>platform/errors · platform/config · platform/paging · platform/filter · platform/security/identity · log · metrics"]
        L3 --> L2 --> L1 --> L0
    end

    subgraph DRV ["Opt-In Driver Modules (Separate go.mod — imported ONLY in cmd/server/main.go)"]
        AMQP["drivers/amqp<br/>(RabbitMQ)"]
        REDIS["drivers/redis<br/>(Redis)"]
        S3["drivers/s3<br/>(MinIO / Amazon S3)"]
        ES["drivers/elastic<br/>(Elasticsearch)"]
    end

    INFRA[("External Services<br/>PostgreSQL · RabbitMQ · Redis · MinIO / S3 · Elasticsearch · Keycloak")]

    SVC --> L3 & L2 & L1 & L0
    SVC -. "main.go registers via Profile.With(...)" .-> DRV
    AMQP & REDIS & S3 & ES -->|"implements L1 interfaces"| L1
    L1 -. "PostgreSQL + in-memory implementations" .-> INFRA
    AMQP & REDIS & S3 & ES --> INFRA
~~~

| Layer | Packages | Responsibility | Dependency rule |
|---|---|---|---|
| **Service code** | `internal/<domain>/`, `cmd/server/` | Your domain rules, SQL tables, and route tables. | Talks only to `platform/` interfaces; `main.go` alone imports `drivers/*`. |
| **L3 (Composition & Profiles)** | `platform/bootstrap`, `platform/profile` | Starts components in dependency waves, applies `Plain` or `DX` conventions, runs migrations, supervises workers, and shuts down in reverse order. | **Nothing imports `bootstrap`.** |
| **L2 (Transports & Edge)** | `platform/http`, `platform/grpc`, `platform/audit`, `platform/email`, `platform/stack` | HTTP/gRPC routing, request binding, response envelopes/errors, auth middleware, OpenAPI validation, stack lifecycle. | May import `L0`, `L1`, and `L2` only. |
| **L1 (Capability Ports)** | `platform/database/sql`, `platform/cache`, `platform/events`, `platform/storage`, `platform/search`, `platform/observability/health` | Small, vendor-neutral Go interfaces (`dxsql.DB`, `cache.Scope`, `events.Bus`, `storage.Store`, `search.Engine`). | Imports `L0` and Go stdlib (no heavy broker/cache/S3/search SDKs). |
| **L0 (Foundation)** | `platform/errors`, `platform/config`, `platform/paging`, `platform/filter`, `platform/security/identity`, `log`, `metrics` | Shared value types and primitives used everywhere. | Imports Go stdlib (and leaf helpers only); never imports `L1`–`L3`. |
| **Opt-in `drivers/*`** | `drivers/amqp`, `drivers/redis`, `drivers/s3`, `drivers/elastic` | Concrete implementations of `L1` interfaces for specific third-party products. | Each is its own nested Go module (`go.mod`) that imports `platform/`, never the reverse. |

### Why all four layers sit flat under `platform/`

If you browse the repository, all 24 packages (`errors`, `http`, `storage`, `bootstrap`, …) sit directly under
`platform/` rather than inside `platform/l0/`, `platform/l1/`, `platform/l2/`, `platform/l3/`. That is deliberate:

1. **Service developers do not need to memorize `L0`–`L3`.** In Go, the folder path *is* the public import path. You
   import by **what you need** (`platform/errors`, `platform/http`, `platform/storage`), just like Go's standard
   library (`errors`, `database/sql`, `net/http`). As a service author, you only ever remember two places: `platform/*`
   in your app code, and `drivers/*` in `cmd/server/main.go`.
2. **Import paths stay stable when internals evolve.** `platform/cache` and `platform/events` started as higher-layer
   adapters before Redis and RabbitMQ moved into `drivers/*`, and are now thin `L1` ports — yet **zero services had to
   change an import line** because the paths stayed `platform/cache` and `platform/events`.
3. **`L0`–`L3` is an internal dependency-direction rule** for SDK contributors so core packages never form circular
   imports and heavy third-party libraries stay isolated in `drivers/*`.

### Exact package-by-package dependency map

The diagram below maps every `platform/` package and opt-in `drivers/*` module to its layer, summarizes what each layer
owns, and shows exactly which lower-layer packages each module depends on and why:

```text
================================================================================
  YOUR SERVICE
    cmd/server/main.go ──> L3 (bootstrap, profile) + opt-in drivers/* (With)
    internal/<domain>/ ──> L2 / L1 / L0 interfaces ONLY (never drivers/*)
    (All L0-L3 packages live flat under platform/<topic> so imports stay short
     and stable; L0-L3 is strictly the internal downward dependency rule.)
================================================================================
        │                                                ▲
        ▼                                                │ (main.go links)
+--------------------------------------------------+   +-----------------------+
|  L3 · COMPOSITION ROOT & PROFILES                |   |  OPT-IN DRIVERS/*     |
|  Summary: Boots the app, resolves the profile,   |   |  (separate go.mod)    |
|  starts waves, and closes resources on shutdown. |   |  Summary: Heavy       |
|  Rule: Nothing inside the SDK imports L3.        |   |  vendor SDKs kept out |
|                                                  |   |  of core until opted  |
|  • platform/bootstrap                            |   |  in via Profile.With. |
|      - uses L2: stack (resolve & run waves)      |   |                       |
|      - uses L1: sql, migrate, cache, events,     |   |  • drivers/amqp       |
|                 storage, search, health          |   |    (RabbitMQ)         |
|                 (typed App accessors & probes)   |   |  • drivers/redis      |
|      - uses L0: config, log, http/style          |   |    (Redis)            |
|                                                  |   |  • drivers/s3         |
|  • platform/profile  (Plain(), DX())             |   |    (MinIO, Amazon S3) |
|      - uses L2: stack, http/middleware           |   |  • drivers/elastic    |
|      - uses L1: sql, cache, events, storage,     |   |    (Elasticsearch)    |
|                 search, security/workload        |   |                       |
|      - uses L0: http/style                       |   |  Rule: Imports INWARD |
+------------------------+-------------------------+   |  to L2 stack.Driver & |
                         │                             |  L1 port interfaces.  |
                         ▼                             +-----------+-----------+
+--------------------------------------------------+               │
|  L2 · TRANSPORTS, EDGE & STACK ENGINE            |               │
|  Summary: HTTP/gRPC boundaries, auth middleware, |               │
|  audit/email publishers, and stack lifecycle.    |               │
|  Rule: Imports L0-L2 only; uses L1 ports, never  |               │
|  concrete vendor drivers.                        |               │
|                                                  |               │
|  • platform/http  (router, handlers, envelopes)  |               │
|      - uses L1: observability/health (/healthz)  |               │
|      - uses L0: errors, filter, paging,          |               │
|                 security/identity, http/style,   |               │
|                 observability/log                |               │
|                                                  |               │
|  • platform/http/middleware                      |               │
|      - uses L1: security/workload,               |               │
|                 authz/{attestation,decision}     |               │
|      - uses L0: security/identity (set Subject)  |               │
|                                                  |               │
|  • platform/http/openapi                         |               │
|      - uses L0: config, errors (request checks)  |               │
|                                                  |               │
|  • platform/grpc/{client,server}                 |               │
|      - uses L1: grpc (status), security/workload |               │
|      - uses L0: errors, security/identity, log   |               │
|                                                  |               │
|  • platform/audit & platform/email               |               │
|      - uses L1: events.Bus (publish w/o AMQP)    |               │
|      - uses L0: security/identity, log           |               │
|                                                  |               │
|  • platform/authz/{check,client}                 |               │
|      - uses L1: authz/{policy,decision},         |               │
|                 security/workload/issuer         |               │
|      - uses L0: observability/log                |               │
|                                                  |               │
|  • platform/stack  (Kind, Driver, Profile, Plan) |<──────────────┤ (exports
|      - stdlib only (config passed via Source)    |               │  stack.Driver)
+------------------------+-------------------------+               │
                         │                                         │
                         ▼                                         ▼
+------------------------------------------------------------------------------+
|  L1 · CAPABILITY PORTS (INTERFACES) & SQL-BACKED HELPERS                     |
|  Summary: Vendor-neutral Go interfaces your business code calls, plus core   |
|  PostgreSQL helpers (migrations, outbox, idempotency, leases, cron).         |
|  Rule: Imports L0 + L1 only; zero heavy broker/cache/S3/search client SDKs.  |
|                                                                              |
|  Zero-dependency ports (Go stdlib only — implemented by drivers/* & memory): |
|    • platform/cache          (cache.Cache / Store)     <── drivers/redis     |
|    • platform/storage        (storage.Store)           <── drivers/s3        |
|    • platform/search         (search.Engine / Index)   <── drivers/elastic   |
|    • platform/observability/health  (health.Checker)                         |
|    • platform/authz/{decision,policy,vocabulary,constraint}                  |
|                                                                              |
|  Core DB & SQL-backed ports (use L0 errors/filter/paging/log):               |
|    • platform/database/sql     (dxsql.DB, Repo[T], Tx)                       |
|    • platform/database/migrate (golang-migrate runner)                       |
|    • platform/events           (events.Bus + SQL outbox) <── drivers/amqp    |
|    • platform/idempotency      (SQL idempotency store)  ──> database/sql     |
|    • platform/lease            (SQL distributed lock)   ──> database/sql     |
|    • platform/schedule         (singleton cron jobs)    ──> database/sql,log |
|                                                                              |
|  Security & RPC ports:                                                       |
|    • platform/security/workload  (+ workload/issuer ──> workload)            |
|    • platform/grpc               (status codes + ForwardSubject ──> errors,  |
|                                   security/identity)                         |
+---------------------------------------+--------------------------------------+
                                        │
                                        ▼
+------------------------------------------------------------------------------+
|  L0 · FOUNDATION PRIMITIVES                                                  |
|  Summary: Shared leaf value types and base utilities imported everywhere     |
|  (errors, config, paging, filters, response style data, identity, logging).  |
|  Rule: Go stdlib (+ tiny leaf helpers) only; NEVER imports L1-L3.            |
|                                                                              |
|    • platform/errors               (typed domain errors + HTTP/gRPC codes)   |
|    • platform/config               (Viper loader, Base, Source)              |
|    • platform/paging               (page/limit/sort params & PaginationInfo) |
|    • platform/filter               (allowlisted query filters ──> errors)    |
|    • platform/http/style           (plain / envelope / dx wire-format data)  |
|    • platform/security/identity    (Subject, Delegation, context helpers)    |
|    • platform/observability/log    (slog pipeline, correlation, redaction)   |
|    • platform/observability/metrics (Prometheus HTTP/gRPC/runtime metrics)   |
|    • platform/profile/dxaccess     (DX role & scope string constants)        |
+------------------------------------------------------------------------------+
```

---

## 2. How `drivers/` connect to `platform/` interfaces

This is the core mechanism behind the entire SDK: **dependency inversion**. Instead of `platform/` importing AWS S3,
Redis, or RabbitMQ, the arrow points the other way — **each driver imports `platform/` and satisfies its interface**.

Follow the exact four-step lifecycle using MinIO/S3 (`drivers/s3` + `platform/storage`) as a concrete example:

### Step 1: `platform/` defines the interface (zero vendor imports)

`platform/storage/storage.go` imports **only the Go standard library**. It declares what any object store must be able
to do, without knowing whether MinIO, Amazon S3, or an in-memory map will run behind it:

```go title="platform/storage/storage.go (L1 interface in core)"
package storage

type Store interface {
    Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
    Get(ctx context.Context, key string) (io.ReadCloser, Object, error)
    Stat(ctx context.Context, key string) (Object, error)
    Delete(ctx context.Context, key string) error
    Check(ctx context.Context) error
    Close() error
}
```

The exact same pattern applies to the other capabilities:

| Capability (`stack.Kind`) | Interface in `platform/` | Concrete driver in `drivers/` | Built-in in-memory fallback in core |
|---|---|---|---|
| `stack.Storage` | `platform/storage.Store` | `drivers/s3` (`s3.MinIO`, `s3.S3`) | `profile.MemoryStorage` |
| `stack.Events` | `platform/events.Bus` | `drivers/amqp` (`amqp.RabbitMQ`) | `profile.MemoryEvents` |
| `stack.Cache` | `platform/cache.Cache` / `cache.Scope` | `drivers/redis` (`redis.Redis`) | `profile.MemoryCache` |
| `stack.Search` | `platform/search.Engine` / `search.Index` | `drivers/elastic` (`elastic.Elasticsearch`) | `profile.MemorySearch` |

### Step 2: `drivers/*` implements the interface and exports a `stack.Driver` value

`drivers/s3/driver.go` imports `platform/storage`, `platform/stack`, and the AWS SDK v2. Its `Open` function connects
to MinIO, verifies the bucket exists, and hands the concrete `*s3.Store` back **typed as the `storage.Store`
interface** inside a `*stack.Unit`:

```go title="drivers/s3/driver.go (inside drivers/s3 nested module)"
var MinIO = stack.Driver{
    Kind: stack.Storage,
    Name: "minio",
    Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
        // 1. Read the `minio:` config block and connect using AWS SDK v2.
        st, err := Open(cfg.Config)
        // 2. Verify bucket access at boot (fail fast).
        if err := st.Check(checkCtx); err != nil {
            return nil, err
        }
        // 3. Return the concrete client behind the platform/storage.Store interface.
        return &stack.Unit{
            Value: storage.Store(st),
            Check: st.Check,
            Close: func(context.Context) error { return st.Close() },
        }, nil
    },
}
```

Notice that `platform/storage` **never imports `drivers/s3`**. Because the import arrow points from `drivers/s3` into
`platform/storage`, the core module compiles cleanly even if `drivers/s3` does not exist in your `go.mod`.

### Step 3: `cmd/server/main.go` is the single wiring point

Your service's `main.go` is the **only** file that imports `drivers/s3`. Calling `.With(s3driver.MinIO)` registers the
`stack.Driver` value into the profile's driver table under `(kind: storage, name: "minio")`:

```go title="cmd/server/main.go"
Profile: profile.DX().With(amqp.RabbitMQ, s3driver.MinIO),
```

```yaml title="config.yaml"
stack:
  storage: minio    # tells bootstrap which registered driver to open
```

### Step 4: `bootstrap` opens the driver and hands your service the interface

~~~mermaid
sequenceDiagram
    participant Main as cmd/server/main.go
    participant Boot as platform/bootstrap
    participant Drv as drivers/s3 (s3.MinIO)
    participant Svc as internal/datasets/service.go

    Main->>Boot: Profile = profile.DX().With(s3.MinIO)
    Boot->>Boot: Read config.yaml (stack.storage = minio)
    Boot->>Drv: Call s3.MinIO.Open(ctx, env)
    Drv-->>Boot: Return *stack.Unit with storage.Store, Check, Close
    Boot->>Boot: Register Check on /healthz/ready and Close on shutdown
    Boot->>Main: Call Wire(ctx, app)
    Main->>Boot: Call app.Storage() to get storage.Store interface
    Main->>Svc: NewService(..., app.Storage(), ...)
    Svc->>Drv: s.files.Put(...) through storage.Store interface
~~~

1. `bootstrap` reads `stack.storage: minio` from `config.yaml` and looks up `"minio"` in the profile.
   *(If you enabled `storage: minio` in `config.yaml` but forgot `.With(s3.MinIO)` in `main.go`, `bootstrap` stops the
   boot immediately and prints the exact `import` line you need, using `profile.Suggest(...)`.)*
2. `bootstrap` calls `s3.MinIO.Open`, stores `Unit.Value` inside `app`, hooks `Unit.Check` into `/healthz/ready`, and
   registers `Unit.Close` for reverse-order shutdown.
3. In `Wire`, `app.Storage()` returns **`storage.Store`** (the interface — never `*s3.Store`).
4. Inside `internal/datasets/service.go`, your business logic calls `s.files.Put(...)` and `s.files.Get(...)`. If you
   later run with `STACK_STORAGE=memory` or switch `config.yaml` to `stack.storage: s3`, `bootstrap` puts a different
   concrete implementation behind that exact same `storage.Store` interface and **zero lines of business code change**.

### Side-effect registration (`init()`) for non-stack hooks

One special case shows the second standard Go driver pattern: `platform/audit.Open(cfg.Auditing, log)` opens a
dedicated RabbitMQ connection for DX auditing, yet core `platform/audit` must stay free of `amqp091-go`.

Just like Go's standard library `database/sql.Register`:

1. Core `platform/audit` exports `audit.RegisterOpener(fn)` (accepting any function that returns an `events.Bus`).
2. `drivers/amqp/driver.go` registers itself inside `func init()` the moment `main.go` imports `drivers/amqp`.
3. Services calling `audit.Open` never import `amqp091-go`, and services that do not audit never pull RabbitMQ into
   their `go.mod`.

---

## 3. `platform/` vs `drivers/`: what separating drivers actually changed

Before `drivers/*` were split into their own nested Go modules (see
[ADR-0007](https://datakaveri.github.io/dx-common-go-docs/next/decisions/nested-driver-modules)), all drivers lived in
the single root `dx-common-go/go.mod`. In Go, `go.mod` and `go.sum` record every dependency of every module you require
— so even a 90-line Notes API on PostgreSQL dragged AWS SDK v2, Elasticsearch, RabbitMQ, Redis, Gin, Zap, and Docker
testcontainers into its dependency graph and security scans.

Here is everything separating `drivers/` changed in practice:

| Area | Before (single monolithic `go.mod`) | After (core `platform/` + nested `drivers/*` modules) |
|---|---|---|
| **Core `go.mod`** | Contained AWS SDK v2, Elasticsearch, RabbitMQ, Redis, Testcontainers, Gin, Zap. | Contains only core `platform/*` + PostgreSQL (`pgx` + `golang-migrate`) + in-memory fallbacks. Zero AWS, Elasticsearch, RabbitMQ, Redis, or Testcontainers. |
| **Service imports** | Services imported concrete adapters from `platform/storage/s3`, `platform/cache/redis`, etc., all from one module. | Business code in `internal/...` still imports `platform/{storage,cache,events,search}` **unchanged**. Only `main.go` imports `drivers/{s3,redis,amqp,elastic}` for the products it uses. |
| **`profile.Plain()` & `profile.DX()`** | Linked all drivers directly into both profiles. | Link only PostgreSQL and zero-dependency in-memory drivers. Heavy drivers are listed via `Suggest(...)` and opted in with `Profile.With(...)`. |
| **Test containers (`dxtest`)** | Lived in the root module, pulling Docker client libs into every service's `go.sum`. | Lives in its own `dxtest/go.mod`, with container integration tests moved to `dxtest/integration/`. Neither core nor any driver imports `dxtest`. |
| **Custom analyzers (`vet`)** | Risked pulling `golang.org/x/tools` into production `go.mod` graphs. | Lives in its own `vet/go.mod`, completely isolated from service builds. |
| **Release versioning** | One version tag for everything. | Core and each nested module carry matching semver tags (`v1.0.0`, `drivers/amqp/v1.0.0`, `drivers/s3/v1.0.0`, ...). |

### Why PostgreSQL stays in core `platform/`

PostgreSQL (`platform/database/sql`) stays inside core `dx-common-go` on purpose: both `profile.Plain()` and
`profile.DX()` enable PostgreSQL by default, and almost every service uses it. Keeping PostgreSQL and the
zero-dependency in-memory drivers in core means a standard PostgreSQL API needs **only one module** in `go.mod`.

### Full module dependency graph (strictly acyclic)

~~~mermaid
flowchart TD
    CORE["dx-common-go<br/>Core platform/* + PostgreSQL + Profiles"]
    APIS["apis<br/>Shared DX gRPC / Protobuf contracts"]
    S3["drivers/s3<br/>MinIO &amp; Amazon S3 (AWS SDK v2)"]
    ES["drivers/elastic<br/>Elasticsearch (go-elasticsearch)"]
    AMQP["drivers/amqp<br/>RabbitMQ (amqp091-go)"]
    REDIS["drivers/redis<br/>Redis (go-redis)"]
    APPID["platform/profile/dxappid<br/>DX AppID gRPC + revocation consumer"]
    DXTEST["dxtest<br/>Docker testcontainers &amp; fake Keycloak"]
    VET["vet<br/>Custom dx vet analyzers"]

    S3 --> CORE
    ES --> CORE
    AMQP --> CORE
    REDIS --> CORE
    APPID --> CORE
    APPID --> APIS
    APPID --> AMQP
    DXTEST --> CORE
    DXTEST --> AMQP
    DXTEST --> REDIS
~~~

---

## 4. Measured impact: leaner binaries & smaller scan surface

Here are real compiled binary sizes and `go.mod` line counts measured directly on `dx-common-go` (`dev-next`):

| Application | Modules required | Compiled binary | `go.mod` lines | Heavy SDKs kept out |
|---|---|---:|---:|---|
| **`examples/quickstart`** | Core only (PostgreSQL) | **33 MB** | 72 | AWS S3, Elasticsearch, Redis, RabbitMQ, Testcontainers |
| **`examples/plain-shop-go`** | Core + `drivers/amqp` + `drivers/redis` | **41 MB** | 85 | AWS S3, Elasticsearch, Testcontainers |
| **`examples/dx-datasets-go`** | Core + `drivers/s3` + `drivers/amqp` | **47 MB** | 109 | Elasticsearch, Redis, Testcontainers |
| **`examples/stack-tour`** | Core + all 4 `drivers/*` | **66 MB** | 110 | Testcontainers |

Key practical advantages:

1. **Up to 50% smaller binaries (33 MB vs 66 MB):** Faster container builds, smaller Docker images, faster Kubernetes
   pod start-up, and less memory usage.
2. **Smaller security / CVE surface:** Security scanners check every library in `go.mod` and `go.sum`. A service that
   never imports `drivers/elastic` or `drivers/s3` is completely unaffected by Elasticsearch or AWS SDK CVEs.
3. **Zero-rewrite infrastructure swaps:** Moving from MinIO to Amazon S3, RabbitMQ to memory, or upgrading a vendor
   client library inside `drivers/*` leaves service business code untouched.
4. **Clear fleet visibility:** Finding every service that depends on Redis or S3 is a single grep for `drivers/redis`
   or `drivers/s3` in `go.mod`.

---

## 5. Rules for adding a new driver in the future

If the platform later adds a new product — for example **Apache Kafka** (`drivers/kafka`), **Google Cloud Storage**
(`drivers/gcs`), or **Memcached** (`drivers/memcached`) — follow these **seven rules** so the SDK stays lean,
consistent, and acyclic:

1. **Implement an existing `platform/` port first.** Target `events.Bus`, `storage.Store`, `cache.Store`, or
   `search.Engine`. Never introduce a vendor-specific interface (`KafkaProducer`) when an existing capability port fits.
   Only add a new `stack.Kind` and port in `platform/` (with an ADR) if the capability itself is brand new.
2. **Give every heavy driver its own nested `go.mod` under `drivers/<product>/`.** Never add a third-party client SDK
   to the root `dx-common-go/go.mod`.
3. **Export a `stack.Driver` value (`Kind`, `Name`, `Summary`, `Defaults`, `Config`, `Open`).** Validate required
   settings in `Config.Validate()`, bound startup dials with `context.WithTimeout`, redact credentials from boot
   errors, and return `*stack.Unit{Value: <platform interface>, Check, Close}` so `/healthz/ready` and reverse
   shutdown work automatically.
4. **Keep vendor types out of exported APIs (`scripts/apiguard.sh`).** Put vendor helpers in
   `drivers/<product>/internal/`. Exported signatures must use only Go stdlib types and `dx-common-go` types (any rare
   exception must be approved and recorded in `api-escape-hatches.txt`).
5. **Register `Suggest(...)` in `platform/profile/profile.go`.** That way `DX_BOOT_MODE=config-check` lists the new
   driver as `(opt-in)` and prints the exact `import` line if a developer turns it on in `config.yaml` without adding
   it to `Profile.With(...)`.
6. **Keep the module graph acyclic; put Docker tests in `dxtest/integration/`.** Fast unit tests belong in
   `drivers/<product>/*_test.go` with zero `testcontainers-go` imports. Live container tests belong in
   `dxtest/integration/<product>/` so no driver module ever imports `dxtest`.
7. **Update the Enforcement Kit, docs, and release tags.** Add the vendor client package to `.golangci.yml`'s
   `depguard` ban list (so services cannot import it directly and bypass `platform/`), document the config block in
   `dx-common-go-docs/docs/next/stack.md`, and publish its matching nested semver tag (`drivers/<product>/vX.Y.Z`).

### Minimal skeleton for a new driver

```go title="drivers/kafka/driver.go (example skeleton)"
package kafka

import (
    "context"
    "errors"
    "strings"
    "time"

    "github.com/datakaveri/dx-common-go/platform/events"
    "github.com/datakaveri/dx-common-go/platform/stack"
)

// Kafka is the opt-in stack driver for events over Apache Kafka.
// Config block: `kafka:` (brokers, group_prefix, ...).
var Kafka = stack.Driver{
    Kind:    stack.Events,
    Name:    "kafka",
    Summary: "Apache Kafka",
    Config:  func() any { return new(Config) },
    Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
        var cfg Config
        if err := env.Config(&cfg); err != nil {
            return nil, err
        }
        dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
        defer cancel()

        bus, err := Open(dialCtx, cfg)
        if err != nil {
            return nil, redactSecrets(err, cfg) // never leak credentials in boot errors
        }
        return &stack.Unit{
            Value: events.Bus(bus),                                   // satisfies platform/events.Bus
            Check: bus.Check,                                         // wired into /healthz/ready
            Close: func(context.Context) error { return bus.Close() }, // closed in reverse order
        }, nil
    },
}

func (c Config) Validate() error {
    if len(c.Brokers) == 0 || strings.TrimSpace(c.Brokers[0]) == "" {
        return errors.New("brokers is required (set kafka.brokers or KAFKA_BROKERS)")
    }
    return nil
}
```

## Where to go next

- Want every single parameter of `stack.Profile`, `stack.Driver`, `style.Config`, and a beginner walkthrough to build
  and initialize your own custom profile? Read
  [Profiles: Complete Parameter Reference and Custom Profile Guide](profiles.md).
- Want to see how `stack.Driver`, `Profile` value copying, and parallel boot waves are coded in Go? Read
  [The stack and profiles](stack.md).
- Ready to see this architecture running in real code? Follow
  [Tutorial 1: Plain Shop](plain-shop/01-overview.md) (`profile.Plain()` + `drivers/amqp` + `drivers/redis`) or
  [Tutorial 2: DX Dataset Vault](dx-datasets/01-overview.md) (`profile.DX()` + `drivers/s3` + `drivers/amqp`).
