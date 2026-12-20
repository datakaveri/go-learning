---
title: "Profiles: Complete Parameter Reference and Custom Profile Guide"
sidebar_label: "Profiles (Reference & Custom)"
description: "Every parameter, field, method, driver, and configuration switch in dx-common-go stack profiles, plus a step-by-step beginner guide to creating and initializing your own profile from scratch."
---

# Profiles: Complete Parameter Reference & Custom Profile Guide

:::note[Next-gen SDK (`dev-next`)]
This guide documents `platform/stack`, `platform/profile`, `platform/http/style`, and `platform/bootstrap` on
`dx-common-go`'s **`dev-next`** branch (all seven phases complete; promotion to `dev` and `v1.0.0` tagging pending).
See [What is dev-next?](index.md).
:::

A **profile** is the blueprint that tells `dx-common-go` which infrastructure capabilities your project supports, which
concrete implementations (**drivers**) are available for each capability, and which ones should start by default.

- If you want to understand the Go design patterns inside `platform/stack` (cloning maps, generic accessors, wave
  sorting), see [The stack and profiles](stack.md).
- If you want to understand why drivers live in separate Go modules (`drivers/*`), see
  [SDK Architecture](sdk-architecture.md).
- **This page** is your hands-on manual and complete reference: **every single parameter, struct field, builder method,
  configuration key, and environment variable** — followed by two complete step-by-step walkthroughs to build and
  initialize a custom profile from scratch.

---

## 1. Plain-English mental model

Before looking at every parameter, here are the five terms used throughout the stack system:

| Term | Plain-English meaning | Go type / place |
|---|---|---|
| **Kind** | A category of infrastructure your service can ask for (database, cache, message broker, file storage, search, login check, HTTP response format). | `stack.Kind` (`platform/stack`) |
| **Driver** | One concrete product or implementation that fulfills a **Kind** (for example, PostgreSQL for `database`, Redis or in-memory for `cache`, MinIO or Amazon S3 for `storage`). | `stack.Driver` (`platform/stack`) |
| **Profile** | A named catalog of **Drivers** plus the default choices for which **Kinds** are turned on when `config.yaml` says nothing. | `stack.Profile` (`platform/stack`, built-ins in `platform/profile`) |
| **Configuration source** | Your YAML (**YAML Ain't Markup Language**) file (`config.yaml`) plus process environment variables that override the profile's defaults at run time. | `config.Source` (`platform/config`) |
| **Bootstrap** | The startup engine (`bootstrap.Run`) that combines your **Profile** and **Configuration source** into a **Plan**, starts every enabled driver in dependency order, hooks up health checks, passes interfaces to your `Wire` function, and closes everything cleanly at shutdown. | `bootstrap.Spec[C]` & `bootstrap.App[C]` (`platform/bootstrap`) |

~~~mermaid
flowchart LR
    P["stack.Profile<br/>(declared in Go code:<br/>offered drivers + defaults)"] --> RES["stack.Resolve()"]
    Y["config.yaml<br/>(stack: block +<br/>driver sections)"] --> RES
    E["Environment variables<br/>(STACK_&lt;KIND&gt;,<br/>POSTGRES_DSN, ...)"] --> RES
    RES --> PLAN["stack.Plan<br/>(validated components<br/>grouped into start waves)"]
    PLAN --> START["stack.Start()<br/>(opens wave 1 in parallel,<br/>then wave 2, ...)"]
    START --> APP["bootstrap.App<br/>(hands platform/ interfaces<br/>to your Wire function)"]
~~~

### The two built-in profiles compared

`dx-common-go` ships with exactly two built-in profiles in `github.com/datakaveri/dx-common-go/platform/profile`:

| Capability (`stack.Kind`) | `profile.Plain()` | `profile.DX()` |
|---|---|---|
| **`database`** | **On by default:** `postgres` | **On by default:** `postgres` |
| **`cache`** | Off by default (`memory` linked; `redis` opt-in) | Off by default (`memory` linked; `redis` opt-in) |
| **`events`** | Off by default (`memory` linked; `rabbitmq` opt-in) | Off by default (`memory` linked; `rabbitmq` opt-in) |
| **`storage`** | Off by default (`memory` linked; `minio`, `s3` opt-in) | Off by default (`memory` linked; `minio`, `s3` opt-in) |
| **`search`** | Off by default (`memory` linked; `elasticsearch` opt-in) | Off by default (`memory` linked; `elasticsearch` opt-in) |
| **`identity`** | Off by default (`oidc`, `keycloak` linked) | **On by default:** `dx` (`oidc`, `keycloak` also linked) |
| **`api`** | **On by default:** `plain` (`envelope` also linked) | **On by default:** `dx` (`plain`, `envelope` also linked) |

Logging (`log/slog`) and telemetry (**OpenTelemetry**) are always built in and never require a profile switch.

---

## 2. Complete reference of every parameter, field, and method

Every signature and default value below comes directly from `platform/stack`, `platform/profile`,
`platform/http/style`, `platform/config`, and `platform/bootstrap`.

### 2.1 Every `stack.Kind` (capabilities)

`stack.Kind` is a named `string` type (`type Kind string`). The SDK defines **seven built-in kinds** (in `stack.Kinds`),
and you can invent **custom kinds** (such as `stack.Kind("payments")` or `stack.Kind("ledger")`) for your own project.

| Constant | String / YAML key | Go interface returned to your code | How your `Wire` function reads it | Purpose |
|---|---|---|---|---|
| `stack.Database` | `"database"` | `dxsql.DB` (and `dxsql.Manager` for transactions) | `app.Database()` and `app.Transactions()` | Relational SQL (**Structured Query Language**) database |
| `stack.Cache` | `"cache"` | `cache.Cache` | `app.Cache()` | Key-value cache (keys auto-prefixed by service name) |
| `stack.Events` | `"events"` | `events.Bus` | `app.Events()` | Asynchronous message broker (publish / subscribe) |
| `stack.Storage` | `"storage"` | `storage.Store` | `app.Storage()` | Binary object / file storage |
| `stack.Search` | `"search"` | `search.Engine` | `app.Search()` | Full-text search engine |
| `stack.Identity` | `"identity"` | `stack.Authenticator` or `stack.AuthenticatorProvider` (e.g. `*profile.DXAuth`) | `app.Authenticator()` (used automatically by `httpx.RouterSpec{App: app}`) or `bootstrap.Use[*profile.DXAuth](app, stack.Identity)` | Caller authentication middleware (**JSON Web Token / JWT**, **OpenID Connect / OIDC**, or DX gateway headers) |
| `stack.API` | `"api"` | `*style.Style` | `app.ResponseStyle()` (used automatically by `httpx.RouterSpec{App: app}`) | Wire shape of HTTP (**Hypertext Transfer Protocol**) JSON (**JavaScript Object Notation**) success and error responses |
| *Custom* | Any lowercase string (e.g. `"payments"`) | Whatever Go interface or struct your driver puts in `Unit.Value` | `bootstrap.Use[MyInterface](app, "payments")` | Any project-specific infrastructure (payment gateway, workflow engine, rules engine, etc.) |

`stack.Off` is the constant `"off"`. Setting any kind to `""`, `"off"`, `"none"`, `"false"`, or `"disabled"` turns it
off.

---

### 2.2 Every `stack.Profile` constructor and method

`stack.Profile` is an **immutable value type**. Every builder method clones the internal maps and returns a **new**
`stack.Profile`, leaving the original untouched. You can safely call `profile.Plain().Named("myproj")...` without
mutating `profile.Plain()` for anything else.

#### Constructors and builder methods

| Function / Method | Parameters | Return | What it does | Failure / edge-case behavior |
|---|---|---|---|---|
| `stack.NewProfile(name, summary)` | `name string`, `summary string` | `Profile` | Creates a completely empty profile: zero drivers linked, zero kinds enabled, zero suggestions. | Never panics. |
| `p.Named(name)` | `name string` | `Profile` | Returns a copy with a new profile name (shown in boot logs, `config-check` output, and error messages). | Never panics. |
| `p.Describe(summary)` | `summary string` | `Profile` | Returns a copy with a new one-line human description (printed in the `config-check` header). | Never panics. |
| `p.With(drivers...)` | `drivers ...stack.Driver` | `Profile` | Registers one or more drivers into the profile. If a driver with the same `(Kind, Name)` already exists, replaces it. Automatically removes any matching `Suggest` entry. | **Panics immediately** if `Kind == ""`, `Name == ""`, `Open == nil`, or `Name` is an "off" word (`""`, `"off"`, `"none"`, `"false"`, `"disabled"`). |
| `p.Enable(k, driver)` | `k stack.Kind`, `driver string` | `Profile` | Turns `k` **on by default** using `driver` (with `optional = false`). | **Panics immediately** if `driver` is not linked in `p` for kind `k`. If `driver` was added via `Suggest`, the panic prints the `how` instructions telling you what to import. |
| `p.Optional(k)` | `k stack.Kind` | `Profile` | Marks `k` as **optional by default**: if its driver fails to start, boot logs a warning, continues, and `Wire` receives `nil` (or a self-reconnecting handle if the driver honors `env.Optional`). | **Important order rule:** always call `.Optional(k)` **after** `.Enable(k, driver)`. Calling `.Enable` afterwards resets `optional` back to `false`! |
| `p.Disable(k)` | `k stack.Kind` | `Profile` | Removes the default enabled choice for `k`, making `k` off by default unless `config.yaml` turns it on. | Safe even if `k` was already off. |
| `p.Suggest(k, driver, how)` | `k stack.Kind`, `driver string`, `how string` | `Profile` | Records a driver that exists in a separate module but is not linked into this binary. `config-check` lists it as `<driver> (opt-in)`, and if `config.yaml` enables it, boot stops with `how` as the hint. | If `(k, driver)` is already linked via `With`, `Suggest` is a no-op. |

#### Inspection methods (read-only)

| Method | Return | What it returns |
|---|---|---|
| `p.IsZero()` | `bool` | `true` when `p` has no name and no drivers (used by `bootstrap` to check whether `Spec.Profile` was set). |
| `p.Name()` | `string` | The profile's name (e.g., `"plain"`, `"dx"`, `"p3dx"`). |
| `p.Summary()` | `string` | The profile's one-line description. |
| `p.Default(k)` | `string` | The driver name that runs by default for kind `k`, or `""` if `k` is off by default. |
| `p.DriverNames(k)` | `[]string` | Sorted list of linked driver names offered for kind `k`. |
| `p.Driver(k, name)` | `(stack.Driver, bool)` | Looks up a specific linked driver by kind and name. |
| `p.KindsOffered()` | `[]stack.Kind` | Every kind that has at least one linked or suggested driver: the built-in kinds first in canonical order, then any custom kinds sorted alphabetically. |

---

### 2.3 Every `stack.Driver` field (all 8 fields)

A `stack.Driver` is a plain Go struct containing metadata plus two functions (`Config` and `Open`).

| Field | Type | Required? | Default when omitted | Exact meaning |
|---|---|---|---|---|
| `Kind` | `stack.Kind` | **Yes** | — | Which capability this driver implements (e.g., `stack.Cache`, `stack.Storage`, or a custom `stack.Kind`). |
| `Name` | `string` | **Yes** | — | Driver name written in `config.yaml` (e.g., `"redis"`, `"minio"`, `"memory"`). Cannot be `"off"`, `"none"`, `"false"`, `"disabled"`, or `""`. |
| `Summary` | `string` | No | `""` | Short human label printed in parentheses in `DX_BOOT_MODE=config-check` (e.g., `"PostgreSQL"`, `"in-process, lost on exit"`). |
| `Section` | `string` | No | `Driver.Name` | Top-level YAML block name that `env.Config(&cfg)` reads. Leave empty if the YAML block has the same name as `Name` (e.g., `redis:` for `"redis"`). Set it when they differ (for example, `DXIdentity` has `Name: "dx"` and `Section: "auth"`, and all three API drivers have `Section: "api"`). |
| `Needs` | `[]stack.Kind` | No | `nil` (Wave 1) | Other kinds that **must already be open** before this driver's `Open` runs. `stack.Resolve` uses `Needs` to sort components into **start waves**, rejects any `Needs` pointing to a kind that is `off`, and rejects dependency cycles. Inside `Open`, retrieve the dependency handle via `env.Use(need)`. |
| `Defaults` | `map[string]any` | No | `nil` | Default settings keyed **relative to `Section`** (for example, `map[string]any{"addr": "localhost:6379", "dial_timeout": "5s"}` for `redis:`). Precedence is lowest-to-highest: `Defaults` → `config.yaml` → environment variables. |
| `Config` | `func() any` | No (recommended) | `nil` | Factory returning a **pointer to a fresh config struct** (e.g., `func() any { return new(Config) }`). When set, `DX_BOOT_MODE=config-check` decodes the YAML/env block into this struct and runs its `Validate() error` method (if it implements `config.Validator`) **without connecting to any external server**. |
| `Open` | `func(ctx context.Context, env *stack.Env) (*stack.Unit, error)` | **Yes** | — | Connects to the backend, verifies reachability, and returns a `*stack.Unit`. If `Open` panics, `stack.Start` recovers the panic and turns it into a clean boot error naming `Kind/Name`. Returning `(nil, nil)` is also caught as a boot error. |

---

### 2.4 Every `stack.Unit` field (all 3 fields)

`Driver.Open` returns a `*stack.Unit` representing the live, running component.

| Field | Type | Required? | What `bootstrap` does with it |
|---|---|---|---|
| `Value` | `any` | **Yes** | Stored in the running stack and handed to `Wire` through `app.Database()`, `app.Cache()`, `app.Storage()`, `bootstrap.Use[T](app, kind)`, etc. Always wrap your concrete client in the capability's interface (e.g., `storage.Store(st)`). |
| `Check` | `func(context.Context) error` | No (`nil` skips) | Registered on the `/healthz/ready` readiness probe under `Driver.Name`. Registered as a **critical** check when required (`Health.Add`), or an **optional** check when `optional: true` (`Health.AddOptional`) so a degraded optional dependency never flips Kubernetes readiness to failing. |
| `Close` | `func(context.Context) error` | No (`nil` skips) | Registered as a shutdown closer in start order. On shutdown (or if a later wave fails during boot), `bootstrap` runs closers **LIFO (Last-In, First-Out)** — newest first — after HTTP/gRPC traffic drains and background workers stop. |

---

### 2.5 Every `stack.Env` field and method (all 6 members)

`stack.Env` is passed to your driver's `Open(ctx, env)` function.

| Member | Kind | Type / Signature | Exact meaning |
|---|---|---|---|
| `env.Logger` | Field | `*slog.Logger` | The application's configured structured logger (`slog`), already honoring `log_level` and `log_format`. |
| `env.Service` | Field | `string` | The service's `Spec.Name` (used for automatic cache key prefixes, default RabbitMQ exchange name, default Elasticsearch index prefix, etc.). |
| `env.Optional` | Field | `bool` | `true` when the profile or `config.yaml` marked this component optional. Drivers that support background reconnection (like `amqp.RabbitMQ`) can inspect `env.Optional`: instead of failing `Open` and giving `Wire` a `nil` handle, they can log a warning, keep dialing in the background, and return a live handle whose `Check` reports status. |
| `env.Config(out)` | Method | `func(out any) error` | Decodes the driver's own YAML block (`Driver.Section` or `Driver.Name`) into `out` (must be a non-nil pointer to a struct), applying `Driver.Defaults`, `config.yaml`, and `SECTION_FIELD` environment variables, and calling `Validate() error` if `out` implements `config.Validator`. |
| `env.Section(name, out)` | Method | `func(name string, out any) error` | Decodes a *different* top-level YAML block (no driver defaults). Used when one driver needs multiple blocks — for example, `profile.DXIdentity` reads `auth:` via `env.Config`, plus `jwt:` and `workload_verifier:` via `env.Section`. |
| `env.Use(k)` | Method | `func(k stack.Kind) any` | Returns the already-started `Unit.Value` of another kind listed in `Driver.Needs`. **Panics loudly** if `k` was not listed in `Driver.Needs` (a driver bug caught immediately at boot). |

---

### 2.6 Every built-in and opt-in driver in `dx-common-go`

#### Built-in drivers (linked in `github.com/datakaveri/dx-common-go/platform/profile`)

| Variable | `Kind` | `Name` | Config `Section` | Built-in `Defaults` | Required settings / notes |
|---|---|---|---|---|---|
| `profile.Postgres` | `database` | `"postgres"` | `postgres:` | `max_conns: 10`, `connect_timeout: "10s"` | **`postgres.dsn`** (`POSTGRES_DSN`) required. Opens a `pgx` pool wrapped as `dxsql.DB`. |
| `profile.MemoryCache` | `cache` | `"memory"` | *(none)* | — | In-process cache, auto-prefixed by `env.Service`. Not shared between replicas. |
| `profile.MemoryEvents` | `events` | `"memory"` | *(none)* | — | In-process event bus; delivers synchronously inside `Publish`. |
| `profile.MemoryStorage` | `storage` | `"memory"` | *(none)* | — | In-process object store; data is lost on process exit. |
| `profile.MemorySearch` | `search` | `"memory"` | *(none)* | — | In-process search engine; scans every stored document. |
| `profile.OIDC` | `identity` | `"oidc"` | `oidc:` | — | **`jwks_url`**, **`issuer`**, **`audience`** required (optional: `leeway_seconds`, `refresh_interval`). Works with any OpenID Connect provider (Keycloak, Auth0, Okta, Entra ID). |
| `profile.Keycloak` | `identity` | `"keycloak"` | `keycloak:` | — | Same OpenID Connect verifier as `OIDC`, reading the `keycloak:` block (`KEYCLOAK_JWKS_URL`, `KEYCLOAK_ISSUER`, `KEYCLOAK_AUDIENCE`). |
| `profile.DXIdentity` | `identity` | `"dx"` | `auth:`, `jwt:`, `workload_verifier:` | `auth.trust_subject_headers: true` | Returns `*profile.DXAuth` (implements `AuthenticatorProvider`, plus `.OptionalAuthenticator()` and `.Workload()` for gRPC). Fails closed if `workload_verifier.enforcement` is unset. |
| `profile.PlainAPI` | `api` | `"plain"` | `api:` | — | Raw JSON results; errors formatted as **RFC 9457** (`application/problem+json`). |
| `profile.DXAPI` | `api` | `"dx"` | `api:` | — | DX response envelope (`{type, title, result, paginationInfo}`) and `urn:dx:*` error types. |
| `profile.EnvelopeAPI` | `api` | `"envelope"` | `api:` | `items: "items"`, `pagination: "pagination"`, `code: "code"`, `message: "message"`, `details: "details"` | Custom fixed-field JSON envelope configured entirely via `api:` (see §2.7). |

#### Opt-in drivers (separate nested Go modules — add with `Profile.With(...)`)

| Import path & variable | `Kind` | `Name` | Config `Section` | Built-in `Defaults` | Required settings / notes |
|---|---|---|---|---|---|
| `drivers/amqp` → `amqp.RabbitMQ` | `events` | `"rabbitmq"` | `rabbitmq:` | `exchange: <env.Service>` | **`rabbitmq.url`** (`RABBITMQ_URL`) required. Waits up to 10s for initial connection; if `optional: true`, warns and continues connecting in the background. |
| `drivers/redis` → `redis.Redis` | `cache` | `"redis"` | `redis:` | `addr: "localhost:6379"`, `dial_timeout: "5s"` | Supports `addr`, `password`, `db`, `dial_timeout`, etc. Keys auto-prefixed by `env.Service`. |
| `drivers/s3` → `s3.MinIO` | `storage` | `"minio"` | `minio:` | `endpoint: "localhost:9000"`, `force_path_style: true` | **`minio.bucket`** (`MINIO_BUCKET`) required; credentials via `MINIO_ACCESS_KEY_ID` / `MINIO_SECRET_ACCESS_KEY`. Verifies bucket exists at boot. |
| `drivers/s3` → `s3.S3` | `storage` | `"s3"` | `s3:` | — | **`s3.bucket`** (`S3_BUCKET`) and `region` / AWS credentials required. Verifies bucket exists at boot. |
| `drivers/elastic` → `elastic.Elasticsearch` | `search` | `"elasticsearch"` | `elasticsearch:` | `addresses: ["http://localhost:9200"]`, `index_prefix: "<env.Service>-"` | Supports `addresses`, `username`, `password`, `index_prefix`, etc. |

---

### 2.7 Every `api:` (`style.Config`) parameter for HTTP responses

When `stack.api` is set to `plain`, `dx`, or `envelope`, the router reads the `api:` configuration block into
`style.Config` (`platform/http/style`). Handlers simply return Go values and errors — they never hand-encode JSON —
so changing `stack.api` changes every endpoint consistently with zero handler edits.

| YAML key (`api.*`) | Env var | Type | Default | Applies to | Exact behavior |
|---|---|---|---|---|---|
| `api.format` | `API_FORMAT` | `string` (`"plain"`, `"dx"`, `"envelope"`) | Set automatically from `stack.api` | All | Overridden by `stack.api` so there is one source of truth. |
| `api.success.fields` | *(map in YAML or `config.Options.Defaults`)* | `map[string]any` | `nil` | `envelope` | Fixed key-value pairs merged into every successful response body (e.g., `{status: "SUCCESS"}`). |
| `api.success.result` | `API_SUCCESS_RESULT` | `string` | `""` | `envelope` | Key name that wraps the handler's return value. **When empty (`""`):** if the handler returns a JSON object, its fields are merged beside `success.fields` at the top level (`{"status":"SUCCESS","id":7}`); if it returns a slice or scalar, it is placed under `"result"`. **When set (e.g., `"data"`):** every result is nested under `"data"`. |
| `api.success.items` | `API_SUCCESS_ITEMS` | `string` | `"items"` | `envelope` | Key name for the slice of rows in a paginated response. |
| `api.success.pagination` | `API_SUCCESS_PAGINATION` | `string` | `"pagination"` | `envelope` | Key name for pagination metadata in a paginated response. |
| `api.error.fields` | *(map in YAML or `config.Options.Defaults`)* | `map[string]any` | `nil` | `envelope` | Fixed key-value pairs merged into every error response body (e.g., `{status: "FAILED"}`). |
| `api.error.code` | `API_ERROR_CODE` | `string` | `"code"` | `envelope` | Key name for the machine-readable error code (e.g., `"error"` → `{"error":"ERR_NOT_FOUND"}`). |
| `api.error.message` | `API_ERROR_MESSAGE` | `string` | `"message"` | `envelope` | Key name for the human-readable error message. |
| `api.error.details` | `API_ERROR_DETAILS` | `string` | `"details"` | `envelope` | Key name for validation field details (omitted when there are no field details). |
| `api.error.status` | `API_ERROR_STATUS` | `string` | `""` (omitted) | `envelope` | When non-empty (e.g., `"statusCode"`), writes the numeric HTTP status code into the JSON body as well as the HTTP status line. |

**Boot-time clash protection:** `style.Config.Build()` refuses to boot if any key in `api.error.fields` duplicates
`code`, `message`, `details`, or `status`, or if any key in `api.success.fields` duplicates `api.success.result`.

:::tip[Success URN namespace when using `stack.api: dx`]
When using `dx` format, error URNs (**Uniform Resource Names**) are fleet-wide (`urn:dx:as:*`, `urn:dx:rs:*`), and
individual handlers can customize their success URN namespace via `httpx.Handle(fn, httpx.WithURNs("datasets"))`,
producing `urn:dx:datasets:success` and `urn:dx:datasets:created`.
:::

---

### 2.8 Every `config.yaml` `stack:` option & environment override

Inside `config.yaml`, the `stack:` block overrides the profile's default enabled drivers. Every key under `stack:` must
be a valid `Kind` offered by the profile — a typo such as `cahce: memory` stops boot immediately and lists the valid
kinds.

```yaml
stack:
  # 1. Short form: string driver name (required — boot fails if unreachable)
  database: postgres
  cache: redis

  # 2. Block form: driver name + optional flag
  events:
    use: rabbitmq
    optional: true       # accepts boolean true/false or string "true"/"false"

  # 3. Disable a kind (even if the profile turns it on by default)
  search: off            # also accepted: none, false, disabled, or ""
  storage: false
```

**Rules verified by `stack.Resolve`:**

- Setting `cache: true` is an **error** (`true is not a driver; name one`).
- Using the block form without `use:` is an **error** (`the block form needs use: <driver>`).
- Every mistake in `stack:` is collected and reported **at once** (`errors.Join`), not one boot attempt at a time.

#### Environment variable overrides

`platform/config` replaces `.` with `_` and reads environment variables at the **highest precedence**
(`Defaults` → `config.yaml` → `Environment`):

| Override goal | Environment variable | Example |
|---|---|---|
| Swap a stack driver | `STACK_<KIND>` | `STACK_CACHE=memory`, `STACK_STORAGE=memory` |
| Disable a stack kind | `STACK_<KIND>=off` | `STACK_DATABASE=off`, `STACK_IDENTITY=off` |
| Set any driver setting | `<SECTION>_<FIELD>` | `POSTGRES_DSN=...`, `REDIS_ADDR=localhost:6379`, `RABBITMQ_URL=amqp://...`, `MINIO_BUCKET=files`, `KEYCLOAK_JWKS_URL=...` |
| Set nested fields | `<SECTION>_<PARENT>_<CHILD>` | `SERVER_PORT=8080`, `API_ERROR_CODE=error` |

---

### 2.9 Every `bootstrap.Spec` field & `bootstrap.App` accessor

To initialize a profile in `cmd/server/main.go`, pass it inside `bootstrap.Spec[C]` to `bootstrap.Run(...)`:

| `bootstrap.Spec[C]` field | Required? | Purpose |
|---|---|---|
| `Name` | **Yes** | Service name (used in logs, telemetry, cache key prefix, default RabbitMQ exchange, default Elasticsearch index prefix). |
| `Version` | No | Build version string logged at startup and attached to traces. |
| `Profile` | **Yes (for stack)** | Your `stack.Profile` value (e.g., `profile.Plain()`, `profile.DX()`, or `myprofile.Profile()`). Leaving it zero disables the stack and falls back to legacy `Deps.Postgres`. |
| `Config` | No | `config.Options`: `Name` (default `"config"`), `Type` (default `"yaml"`), `Paths` (default `".", "./configs", "/app/configs"`), `Defaults` (`map[string]any` — ideal place for custom `api.*` envelope defaults!), `EnvPrefix` (leave empty). |
| `Load` | No | Custom config loader (`func(config.Options) (*C, error)`). Leave `nil` to use standard `config.Load[C]`. |
| `Deps` | No | When using a `Profile`, use `Deps` **only for `Migrations`** (`bootstrap.Migrations(fs, dir, table)`). Do **not** set `Deps.Postgres` when the stack runs `database: postgres` — `bootstrap` detects the duplicate and stops boot. |
| `Wire` | **Yes** | `func(ctx context.Context, app *bootstrap.App[C]) (http.Handler, error)` — the only service-specific wiring function. Receives ready infrastructure and returns your HTTP router. |
| `GRPC` | No | Optional internal gRPC (**gRPC Remote Procedure Calls**) server factory (`func(*App[C]) (Servable, error)`), started and drained alongside HTTP. |
| `TLS` | No | Optional hook (`func(*tls.Config) error`) to customize HTTP TLS (**Transport Layer Security**) beyond `server.tls`. |

#### Boot modes (`DX_BOOT_MODE`)

The same compiled binary supports three operational roles via the `DX_BOOT_MODE` environment variable:

| `DX_BOOT_MODE` value | What it does |
|---|---|
| *(unset)* or `serve` | Normal boot: load config → resolve stack → migrate → open stack waves → `Wire` → serve HTTP/gRPC. |
| `config-check` | Loads config, resolves the stack, runs every driver's `Config()` + `Validate()`, prints the resolved stack table, and exits `0` **without dialing any database, broker, or port**. |
| `migrate-only` | Applies `Deps.Migrations` and exits `0` without serving (used by deployment pre-sync jobs). Fails loudly if no migrations are declared. |

#### Reading handles in `Wire` (`*bootstrap.App[C]`)

| Method on `app` | Return type | When kind is `off` | When kind is `optional: true` and failed |
|---|---|---|---|
| `app.Database()` | `dxsql.DB` | Stops boot with the exact `config.yaml` fix | Returns `nil` |
| `app.Transactions()` | `dxsql.Manager` | Stops boot with the exact `config.yaml` fix | Returns `nil` |
| `app.Cache()` | `cache.Cache` | Stops boot with the exact `config.yaml` fix | Returns `nil` |
| `app.Events()` | `events.Bus` | Stops boot with the exact `config.yaml` fix | Returns `nil` |
| `app.Storage()` | `storage.Store` | Stops boot with the exact `config.yaml` fix | Returns `nil` |
| `app.Search()` | `search.Engine` | Stops boot with the exact `config.yaml` fix | Returns `nil` |
| `app.Authenticator()` | `func(http.Handler) http.Handler` | Returns `nil` | Returns `nil` |
| `app.ResponseStyle()` | `*style.Style` | Returns `nil` (router falls back to DX style) | Returns `nil` |
| `app.Stack()` | `*stack.Plan` | Returns `nil` (only if `Spec.Profile` is zero) | Returns the resolved `*stack.Plan` |
| `bootstrap.Use[T](app, kind)` | `T` (any custom interface/struct) | Stops boot with the exact `config.yaml` fix | Returns zero value of `T` (`nil` for interfaces/pointers) |

:::tip[Always prefer `app.Database()` over `app.DB`]
`app.DB` and `app.Tx` are fields that hold `nil` when no database is enabled, which turns a configuration mistake into
a runtime nil-pointer panic on the first query. `app.Database()` and `app.Transactions()` stop boot immediately with an
actionable error message.
:::

---

## 3. Step-by-step: create a custom profile for your project (recommended path)

Most teams should **extend `profile.Plain()`** rather than starting from zero. Extending `profile.Plain()` gives you
PostgreSQL, all four in-memory test drivers (`memory` for cache, events, storage, search), `oidc`, `keycloak`, `plain`,
and `envelope` API styles right away — and lets you layer your organization's conventions on top in **one tiny
package** that every service in your project imports.

In fact, this is the exact pattern used in production by external projects such as `p3dx_gov_layer` (whose
`internal/p3dxprofile/profile.go` extends `profile.Plain()` with `amqp.RabbitMQ`, optional events, and a custom
`{status, error, message}` envelope without modifying a single line of `dx-common-go`).

Let's build a complete project profile for a fictional team — **Acme Platform** — that standardizes on:

1. **PostgreSQL** (`database: postgres`, required)
2. **Redis** (`cache: redis`, enabled by default, linked from `drivers/redis`)
3. **RabbitMQ** (`events: rabbitmq`, enabled by default and **optional** so services degrade gracefully if the broker
   is offline, linked from `drivers/amqp`)
4. **Keycloak** (`identity: keycloak`, enabled by default)
5. **Custom JSON envelope** (`api: envelope`) producing `{"status": "OK", ...}` on success and
   `{"status": "ERROR", "errorCode": "...", "message": "..."}` on errors

### Step 1: Install the core SDK and the opt-in drivers your profile links

From your project root:

```bash
go get github.com/datakaveri/dx-common-go@dev-next
go get github.com/datakaveri/dx-common-go/drivers/redis@dev-next
go get github.com/datakaveri/dx-common-go/drivers/amqp@dev-next
```

Notice what we did **not** install: `drivers/s3` and `drivers/elastic`. Your services stay lean, yet `profile.Plain()`
still carries `Suggest` hints for `minio`, `s3`, and `elasticsearch` so anyone who accidentally turns one on in
`config.yaml` gets the exact import command.

### Step 2: Create your reusable profile package (`internal/acmeprofile/profile.go`)

Put your profile in a dedicated internal package (or a shared company module if you have multiple repositories):

```go title="internal/acmeprofile/profile.go"
// Package acmeprofile defines the standard stack profile and HTTP response
// conventions shared across all Acme Platform Go services.
package acmeprofile

import (
    "github.com/datakaveri/dx-common-go/drivers/amqp"
    "github.com/datakaveri/dx-common-go/drivers/redis"
    "github.com/datakaveri/dx-common-go/platform/profile"
    "github.com/datakaveri/dx-common-go/platform/stack"
)

// Profile returns the Acme Platform stack profile:
//   - database: postgres (required)
//   - cache:    redis (required)
//   - events:   rabbitmq (optional — services boot in degraded mode if down)
//   - identity: keycloak (required)
//   - api:      envelope (matches DefaultAPIConfig)
func Profile() stack.Profile {
    return profile.Plain().
        Named("acme").
        Describe("Acme Platform services (PostgreSQL, Redis, optional RabbitMQ, Keycloak, envelope)").
        // 1. Register opt-in drivers so they are linked and available to config.yaml.
        With(redis.Redis, amqp.RabbitMQ).
        // 2. Choose which kinds are ON by default.
        Enable(stack.Database, "postgres").
        Enable(stack.Cache, "redis").
        Enable(stack.Events, "rabbitmq").Optional(stack.Events). // Optional AFTER Enable!
        Enable(stack.Identity, "keycloak").
        Enable(stack.API, "envelope")
}

// DefaultAPIConfig returns the api.* defaults for bootstrap's config.Options.Defaults.
// Every Acme service gets the same JSON envelope without copying these lines
// into every config.yaml file.
func DefaultAPIConfig() map[string]any {
    return map[string]any{
        "api.success.fields": map[string]any{"status": "OK"},
        "api.error.fields":   map[string]any{"status": "ERROR"},
        "api.error.code":     "errorCode",
        "api.error.message":  "message",
        "api.error.status":   "httpStatus",
    }
}
```

Look closely at line 27:

```go
Enable(stack.Events, "rabbitmq").Optional(stack.Events)
```

Calling `.Optional(stack.Events)` **immediately after** `.Enable(stack.Events, "rabbitmq")` is essential — calling
`.Enable` resets the optional flag to `false`.

### Step 3: Define your service config struct (`internal/config/config.go`)

Every service config struct embeds `config.Base`. You do **not** need fields for `postgres:`, `redis:`, `rabbitmq:`,
`keycloak:`, or `api:` — each driver reads its own block directly from `config.Source`!

```go title="internal/config/config.go"
package config

import dxconfig "github.com/datakaveri/dx-common-go/platform/config"

// Config holds platform base settings plus settings unique to this service.
type Config struct {
    dxconfig.Base `mapstructure:",squash"`
    Currency      string `mapstructure:"currency"`
}
```

### Step 4: Initialize the profile in `cmd/server/main.go`

Pass `acmeprofile.Profile()` to `Spec.Profile`, pass `acmeprofile.DefaultAPIConfig()` to `Spec.Config.Defaults`, and
hand `app` to `httpx.NewRouter`:

```go title="cmd/server/main.go"
package main

import (
    "context"
    "net/http"

    "acme/orders/internal/acmeprofile"
    "acme/orders/internal/config"

    "github.com/datakaveri/dx-common-go/platform/bootstrap"
    dxconfig "github.com/datakaveri/dx-common-go/platform/config"
    httpx "github.com/datakaveri/dx-common-go/platform/http"
)

func main() {
    bootstrap.Run(bootstrap.Spec[config.Config]{
        Name:    "acme-orders",
        Version: "0.1.0",
        Profile: acmeprofile.Profile(),
        Config: dxconfig.Options{
            Defaults: acmeprofile.DefaultAPIConfig(),
        },
        Wire: wire,
    })
}

func wire(_ context.Context, app *bootstrap.App[config.Config]) (http.Handler, error) {
    // 1. Read ready infrastructure interfaces (never concrete vendor clients).
    db := app.Database()                    // dxsql.DB
    cache := app.Cache().Namespace("order") // cache.Scope (backed by Redis or memory)
    bus := app.Events()                     // events.Bus (may be nil or reconnecting if optional)

    // 2. Build your router: passing App automatically wires:
    //    - Health checks (/healthz/live, /healthz/ready) for Postgres, Redis, RabbitMQ
    //    - Authentication middleware from stack.identity (Keycloak)
    //    - JSON response envelope & error formatting from stack.api (acme envelope)
    return httpx.NewRouter(httpx.RouterSpec{
        Base: "/api/v1",
        App:  app,
    },
        httpx.Routes("/orders",
            httpx.GET("/{id}", httpx.Handle(func(ctx context.Context, r struct {
                ID string `path:"id"`
            }) (map[string]any, error) {
                _, _, _ = db, cache, bus
                return map[string]any{"orderId": r.ID, "state": "confirmed"}, nil
            })),
        ),
    ), nil
}
```

With that router in place:

- A successful `GET /api/v1/orders/42` returns HTTP `200`:
  ```json
  {
      "status": "OK",
      "orderId": "42",
      "state": "confirmed"
  }
  ```
- A `platform/errors.NotFound("ORDER_NOT_FOUND", "order 42 does not exist")` returns HTTP `404`:
  ```json
  {
      "status": "ERROR",
      "errorCode": "ORDER_NOT_FOUND",
      "message": "order 42 does not exist",
      "httpStatus": 404
  }
  ```

### Step 5: Write a minimal `config.yaml`

Because your profile already enabled `postgres`, `redis`, `rabbitmq` (optional), `keycloak`, and `envelope`, your
`config.yaml` only supplies connection settings — no repetitive `stack:` boilerplate needed!

```yaml title="config.yaml"
server:
  port: 8080

postgres:
  dsn: "postgres://acme:acme@localhost:5432/orders?sslmode=disable"

redis:
  addr: "localhost:6379"

rabbitmq:
  url: "amqp://guest:guest@localhost:5672/"

keycloak:
  jwks_url: "http://localhost:8081/realms/acme/protocol/openid-connect/certs"
  issuer: "http://localhost:8081/realms/acme"
  audience: "acme-orders"
```

If one particular Acme service does **not** need a cache (say, a read-only reporting service), it keeps the exact same
`acmeprofile.Profile()` in Go and turns cache off with **two lines** in its own `config.yaml`:

```yaml
stack:
  cache: off
```

### Step 6: Verify the profile without starting any Docker containers

Run `DX_BOOT_MODE=config-check` to validate every config block and inspect the resolved stack table:

```bash
DX_BOOT_MODE=config-check go run ./cmd/server
```

```text
profile acme — Acme Platform services (PostgreSQL, Redis, optional RabbitMQ, Keycloak, envelope)
KIND      DRIVER                                      CHOSEN BY  START WAVE  ALSO AVAILABLE
database  postgres (PostgreSQL)                       profile    1
cache     redis (Redis)                               profile    1           memory
events    rabbitmq (RabbitMQ), optional               profile    1           memory
storage   off                                                                memory, minio (opt-in), s3 (opt-in)
search    off                                                                memory, elasticsearch (opt-in)
identity  keycloak (Keycloak (OpenID Connect))        profile    1           oidc
api       envelope (your own fields, set in api:)     profile    1           plain
logging   slog (built in)
telemetry OpenTelemetry (built in)

acme-orders: config ok (DX_BOOT_MODE=config-check — not starting)
```

And to run the exact same binary on your laptop with **zero Redis, RabbitMQ, or Keycloak containers**:

```bash
STACK_CACHE=memory STACK_EVENTS=memory STACK_IDENTITY=off go run ./cmd/server
```

---

## 4. Step-by-step: build a profile completely from scratch (`stack.NewProfile`) + custom kind & driver

Sometimes extending `profile.Plain()` is not enough:

- You want a **strictly minimal catalog** (for example, disallowing `oidc` or `envelope` completely).
- Or your project needs a **brand-new capability (`stack.Kind`)** that does not exist in the 7 built-in kinds — such
  as a **payment gateway**, a **workflow engine**, or a **feature-flag store** — and you want `bootstrap` to manage its
  configuration, dependency wave ordering, health check, and shutdown just like PostgreSQL and Redis.

Here is how to build a profile **100% from scratch** with `stack.NewProfile`, including a custom kind `"payments"` that
depends on `stack.Database` (so `bootstrap` automatically puts it in **Start Wave 2**, after PostgreSQL is open).

### Step 1: Define the custom kind and interface (`internal/payments/payments.go`)

Just like `platform/storage` or `platform/cache`, keep the interface small and vendor-neutral:

```go title="internal/payments/payments.go"
package payments

import (
    "context"

    "github.com/datakaveri/dx-common-go/platform/stack"
)

// Kind is the custom stack capability name used in config.yaml (`stack: payments: ...`)
// and in bootstrap.Use[payments.Gateway](app, payments.Kind).
const Kind stack.Kind = "payments"

// Gateway is the vendor-neutral interface your business code calls.
type Gateway interface {
    Charge(ctx context.Context, orderID string, amountCents int64) (receiptID string, err error)
}
```

### Step 2: Implement a driver with `stack.Driver` (`internal/payments/driver.go`)

Notice every single field of `stack.Driver` in action — including `Needs: []stack.Kind{stack.Database}` and
`env.Use(stack.Database)`:

```go title="internal/payments/driver.go"
package payments

import (
    "context"
    "errors"
    "fmt"
    "strings"

    dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
    "github.com/datakaveri/dx-common-go/platform/stack"
)

// StripeConfig is decoded from the `stripe:` YAML block (and STRIPE_* env vars).
type StripeConfig struct {
    APIKey   string `mapstructure:"api_key"`
    Currency string `mapstructure:"currency"`
}

// Validate runs automatically during `DX_BOOT_MODE=config-check` and normal boot.
func (c StripeConfig) Validate() error {
    if strings.TrimSpace(c.APIKey) == "" {
        return errors.New("api_key is required (set stripe.api_key or STRIPE_API_KEY)")
    }
    return nil
}

// Compile-time guarantee that *stripeGateway satisfies Gateway.
var _ Gateway = (*stripeGateway)(nil)

type stripeGateway struct {
    db       dxsql.DB
    currency string
}

func (g *stripeGateway) Charge(ctx context.Context, orderID string, amountCents int64) (string, error) {
    // Call provider API and record receipt using g.db ...
    return fmt.Sprintf("rcpt_%s_%d_%s", orderID, amountCents, g.currency), nil
}

// Stripe is a concrete stack.Driver for the custom `payments` kind.
var Stripe = stack.Driver{
    Kind:     Kind,
    Name:     "stripe",
    Summary:  "Stripe payments backed by SQL ledger",
    Section:  "stripe", // optional here since Name is already "stripe"
    Needs:    []stack.Kind{stack.Database},
    Defaults: map[string]any{"currency": "INR"},
    Config:   func() any { return new(StripeConfig) },
    Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
        var cfg StripeConfig
        if err := env.Config(&cfg); err != nil {
            return nil, err
        }
        // Safe because stack.Database is listed in Needs — Wave 1 finished first.
        db := env.Use(stack.Database).(dxsql.DB)

        gw := &stripeGateway{db: db, currency: cfg.Currency}
        return &stack.Unit{
            Value: Gateway(gw),
            Check: func(ctx context.Context) error { return db.Check(ctx) },
            Close: func(context.Context) error { return nil },
        }, nil
    },
}

// Fake is an in-memory driver for local development and automated tests.
var Fake = stack.Driver{
    Kind:    Kind,
    Name:    "fake",
    Summary: "in-process stub gateway (no network calls)",
    Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
        return &stack.Unit{Value: Gateway(&fakeGateway{})}, nil
    },
}

type fakeGateway struct{}

func (*fakeGateway) Charge(_ context.Context, orderID string, _ int64) (string, error) {
    return "fake_rcpt_" + orderID, nil
}
```

### Step 3: Assemble the blank-slate profile (`internal/billingprofile/profile.go`)

Now start from an **empty** `stack.NewProfile(...)`, cherry-pick the exact built-in drivers you want from
`platform/profile`, add your custom drivers, and declare defaults:

```go title="internal/billingprofile/profile.go"
package billingprofile

import (
    "acme/billing/internal/payments"

    "github.com/datakaveri/dx-common-go/platform/profile"
    "github.com/datakaveri/dx-common-go/platform/stack"
)

// Profile builds a minimal billing stack from scratch:
// ONLY Postgres, PlainAPI, and our custom payments kind exist in this catalog.
func Profile() stack.Profile {
    return stack.NewProfile("billing", "Minimal billing service with custom payments kind").
        // Cherry-pick built-in drivers from platform/profile:
        With(profile.Postgres, profile.PlainAPI).
        // Add our custom capability's drivers:
        With(payments.Stripe, payments.Fake).
        // Suggest an external driver not linked yet:
        Suggest(stack.Cache, "redis", "import drivers/redis and add .With(redis.Redis)").
        // Choose defaults:
        Enable(stack.Database, "postgres").
        Enable(stack.API, "plain").
        Enable(payments.Kind, "stripe")
}
```

### Step 4: Initialize it in `cmd/server/main.go` and read the custom handle with `bootstrap.Use`

```go title="cmd/server/main.go"
func main() {
    bootstrap.Run(bootstrap.Spec[config.Config]{
        Name:    "acme-billing",
        Profile: billingprofile.Profile(),
        Wire: func(_ context.Context, app *bootstrap.App[config.Config]) (http.Handler, error) {
            // Built-in accessor for PostgreSQL:
            db := app.Database()
            // Generic accessor for our custom kind:
            gw := bootstrap.Use[payments.Gateway](app, payments.Kind)

            _ = db
            return httpx.NewRouter(httpx.RouterSpec{Base: "/api", App: app},
                httpx.Routes("/charges",
                    httpx.POST("", httpx.Handle(func(ctx context.Context, req struct {
                        OrderID     string `json:"orderId" validate:"required"`
                        AmountCents int64  `json:"amountCents" validate:"gt=0"`
                    }) (map[string]string, error) {
                        receipt, err := gw.Charge(ctx, req.OrderID, req.AmountCents)
                        if err != nil {
                            return nil, err
                        }
                        return map[string]string{"receiptId": receipt}, nil
                    }), httpx.Public()),
                ),
            ), nil
        },
    })
}
```

### Step 5: Verify start waves with `DX_BOOT_MODE=config-check`

```yaml title="config.yaml"
postgres:
  dsn: "postgres://acme:acme@localhost:5432/billing?sslmode=disable"
stripe:
  api_key: "sk_test_placeholder"
```

```bash
DX_BOOT_MODE=config-check go run ./cmd/server
```

```text
profile billing — Minimal billing service with custom payments kind
KIND      DRIVER                                      CHOSEN BY  START WAVE  ALSO AVAILABLE
database  postgres (PostgreSQL)                       profile    1
cache     off                                                                redis (opt-in)
api       plain (plain JSON, RFC 9457 errors)         profile    1
payments  stripe (Stripe payments backed by SQL...)   profile    2           fake
logging   slog (built in)
telemetry OpenTelemetry (built in)

acme-billing: config ok (DX_BOOT_MODE=config-check — not starting)
```

Notice `START WAVE 2` on `payments`:

1. `bootstrap` opens Wave 1 (`database` and `api`) in parallel.
2. Only after PostgreSQL is open and reachable does Wave 2 open `payments: stripe`, passing the live `dxsql.DB` through
   `env.Use(stack.Database)`.
3. If someone sets `STACK_DATABASE=off` while `payments: stripe` is enabled, `stack.Resolve` stops the boot immediately:
   `stack.payments: driver "stripe" needs database, which is off; enable it (stack: database: <driver>)`.
4. For local tests without Stripe credentials, run `STACK_PAYMENTS=fake go run ./cmd/server` — `fake` has no `Needs`
   and runs in Wave 1!
5. At shutdown, `bootstrap` closes Wave 2 (`payments`) **before** Wave 1 (`database`), so your payment gateway never
   loses its database pool while draining.

---

## 5. Common mistakes and troubleshooting

| Mistake | What happens at boot | How to fix it |
|---|---|---|
| Calling `.Optional(k)` **before** `.Enable(k, driver)` | `.Enable` overwrites `choice{driver: driver}`, resetting `optional` to `false`, so a down dependency blocks boot. | Always chain `.Enable(k, driver).Optional(k)` in that exact order. |
| Enabling a driver in `config.yaml` that is only `Suggest`ed | Boot stops with: `stack.storage: "minio" is a storage driver this service does not link in; import ...` | Add the `drivers/*` module to `go.mod` and `.With(s3.MinIO)` in `main.go` (or your profile). |
| Setting both `Spec.Profile` (with `database: postgres`) and `Deps.Postgres` | Boot stops with: `the database is declared twice: in Deps.Postgres and in the "..." profile's stack` | Remove `Deps.Postgres`. Keep `Deps` only for `Deps.Migrations` (migrations automatically reuse the `postgres:` config block). |
| Writing `stack: { cache: true }` in `config.yaml` | Boot stops with: `stack.cache: true is not a driver; name one` | Name the concrete driver (`cache: redis` or `cache: memory`). |
| Calling `app.Cache()` when `cache: off` | Boot stops cleanly with the exact `stack:` snippet and list of available drivers. | Enable `cache` in your profile or `config.yaml`, or remove the unused `app.Cache()` call. |
| Putting `"code"` inside `api.error.fields` when `api.error.code` is also `"code"` | Boot stops with: `api.error: fields.code clashes with the key the error code is written under` | Use distinct field names (e.g., `fields: {status: FAILED}` and `code: error`). |
| Calling `env.Use(stack.Database)` without listing `stack.Database` in `Driver.Needs` | Boot fails with: `driver payments/stripe panicked: stack: driver used "database" without listing it in Needs` | Add `Needs: []stack.Kind{stack.Database}` to your `stack.Driver` struct. |
| Missing `Config: func() any { ... }` on a custom `stack.Driver` | `DX_BOOT_MODE=config-check` skips validating your driver's YAML block, so typos are only caught when `Open` runs. | Always supply `Config` and a `Validate() error` method on the config struct. |

---

## 6. Further reading

- [The stack and profiles](stack.md) — deep dive into the Go idioms inside `platform/stack` (value cloning, panic-to-error
  recovery, parallel wave execution).
- [SDK Architecture](sdk-architecture.md) — why `platform/` and `drivers/*` are separate modules and the 7 rules for
  adding new drivers.
- [Tutorial: Plain E-Commerce API](plain-shop/01-overview.md) — hands-on tutorial using `profile.Plain()` with
  PostgreSQL, Keycloak, RabbitMQ, and Redis.
- [Tutorial: DX Dataset Vault](dx-datasets/01-overview.md) — hands-on tutorial using `profile.DX()` with DX envelopes,
  MinIO, OpenAPI drift tests, and the lint kit.
- [Response styles (dx-common-go-docs)](https://datakaveri.github.io/dx-common-go-docs/next/response-styles) — wire-level
  examples of `plain`, `envelope`, and `dx` HTTP responses.
