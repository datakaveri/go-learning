---
title: "DX Dataset Vault Tutorial — 7. Hands-On: The DX Enforcement Kit in Action"
sidebar_label: "7. Enforcement Kit (Hands-On)"
description: Practical, step-by-step guide and live demo of the DX Enforcement Kit — what is allowed, what is forbidden, what happens when you break each rule, and how the ratchet works.
---

# Hands-On: The DX Enforcement Kit in Action

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status.
:::

Every engineering team starts with good intentions written in a wiki: *"always use `log/slog`, never call `os.Getenv`,
always use `platform/http`, never write raw `LIMIT/OFFSET` SQL."* Six months later, three services import `zap`, two
use `gin`, one reads `os.Getenv` inside a handler, and nobody notices until a security audit or SDK upgrade breaks.

The **DX Enforcement Kit** turns those wiki wishes into **automated guardrails** shipped directly inside `dx-common-go`.
Instead of hoping everyone remembers the rules, three fast commands check your code locally and in **CI** (Continuous
Integration — automated checks run on every pull request).

~~~mermaid
flowchart LR
    Code["Your Go service"] --> L1["1. dx lint config -check<br/>Did anyone tamper with .golangci.yml?"]
    L1 --> L2["2. golangci-lint run ./...<br/>Forbidden imports, calls &amp; slog rules"]
    L2 --> L3["3. dx vet ./...<br/>Semantic Go analyzers (ownserver, sqlpaging)"]
    L3 --> Pass["Ready for review &amp; CI"]
~~~

*(Want to learn how the custom Go analyzers work under the hood? Read the companion deep dive
[Lint kit and analyzers](../enforcement-kit.md) and the reference page
[Enforcement kit](https://datakaveri.github.io/dx-common-go-docs/next/enforcement-kit).)*

## 1. Cheat sheet: what is forbidden vs what is allowed

### A. Forbidden third-party imports (`depguard` — *"One way to do each thing"*)

A DX service reaches infrastructure **through `dx-common-go` interfaces only**, so the SDK can swap underlying
libraries later without rewriting twenty-six services.

| Concern | Forbidden imports | Allowed (the DX way) |
|---|---|---|
| **Logging** | `log` (stdlib), `go.uber.org/zap`, `sirupsen/logrus`, `rs/zerolog`, legacy `dx-common-go/logging` | `log/slog` (`app.Logger`) + `platform/observability/log` (`dxlog.Err`) |
| **HTTP routing** | `gin-gonic/gin`, `go-chi/chi`, `gorilla/mux`, `labstack/echo` | `platform/http` (`httpx.NewRouter`, `httpx.Handle`, `httpx.Routes`) |
| **PostgreSQL** | `jackc/pgx`, `lib/pq`, `jmoiron/sqlx`, `gorm.io/gorm` | `platform/database/sql` (`dxsql.DB`, `dxsql.Repo[T]`, `app.Transactions()`) — or named escape hatch `platform/database/sql/pgx` only for pgx-specific features |
| **Messaging** | `rabbitmq/amqp091-go`, `streadway/amqp` | `platform/events` (`events.Bus`, `events.NewTopic[T]`); opt into `drivers/amqp` only in `main.go` |
| **Caching** | `redis/go-redis`, `go-redis/redis` | `platform/cache` (`cache.Scope`, `cache.GetOrLoad`); opt into `drivers/redis` only in `main.go` |
| **Configuration** | `spf13/viper`, `joho/godotenv`, `kelseyhightower/envconfig` | `platform/config` (embed `config.Base`) |
| **JWT tokens** | `golang-jwt/jwt`, `lestrrat-go/jwx` | `platform/security/identity` (`httpx.Actor`) and `platform/security/workload` |

### B. Forbidden function calls (`forbidigo`) & logging rules (`sloglint`)

| Rule | Forbidden | Allowed | Why |
|---|---|---|---|
| **Stdout prints** | `fmt.Println(...)`, `fmt.Printf(...)`, `fmt.Print(...)` | `app.Logger.InfoContext(ctx, ...)` | Unstructured stdout lines lose `request_id`, `user_id`, and JSON formatting. |
| **Raw env reads** | `os.Getenv(...)`, `os.LookupEnv(...)`, `os.Environ()` | Fields on your `Config` struct (`platform/config`) | Typed config validates at boot (`config-check`) and is documented in one place. *(Relaxed in `*_test.go` for integration test flags.)* |
| **Log context** | `logger.Info("saved", ...)` when `ctx` is in scope | `logger.InfoContext(ctx, "saved", ...)` | `*Context` attaches `request_id`, `user_id`, and `trace_id` automatically. |
| **Typed log attrs** | `logger.InfoContext(ctx, "saved", "id", id)` | `logger.InfoContext(ctx, "saved", slog.String("dataset_id", id))` | Untyped pairs compile even with an odd count and silently log `!BADKEY`. |
| **Log message & keys** | `"Created Dataset " + id`, key `"datasetId"` | Static lowercase `"dataset created"`, `snake_case` key `"dataset_id"` | Constant messages and consistent keys make log search reliable across services. |
| **Correctness & security** | Unclosed HTTP response bodies, unchecked `rows.Err()`, dropped contexts, hardcoded secrets | Checked by `bodyclose`, `rowserrcheck`, `contextcheck`, `errcheck`, `gosec`, `misspell` | Catches resource leaks and security bugs automatically. |

### C. Semantic Go analyzers (`dx vet ./...`)

Some bugs cannot be spotted by looking at `import` lines alone — you have to inspect Go types and SQL strings. That is
what `dx vet` checks:

| Analyzer | Forbidden pattern | Allowed (the DX way) |
|---|---|---|
| **`ownserver`** | Calling `http.ListenAndServe`, `(*http.Server).ListenAndServe`, `ListenAndServeTLS`, or `(*grpc.Server).Serve` yourself | Return your handler from `bootstrap.Spec.Wire` (or `Spec.GRPC`) so `bootstrap.Run` manages readiness, draining, and shutdown budgets. |
| **`sqlpaging`** | Hand-written `SELECT ... LIMIT $1 OFFSET $2` inside SQL strings | Use `dxsql`'s `Query.Paged(ctx, params.Request)` (or `Query.Keyset` for deep lists). |

---

## 2. Step-by-step practical lab: break the rules on purpose!

The best way to understand the enforcement kit is to **trigger it yourself** inside `examples/dx-datasets-go/` and see
every error message firsthand.

### Step 1: Generate `.golangci.yml` from the SDK

Every DX service generates its `.golangci.yml` from the exact version of `dx-common-go` pinned in `go.mod`:

```bash
cd examples/dx-datasets-go

# Generate or refresh .golangci.yml in place while preserving any ratchet block
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx lint config

# Verify our current clean service passes all 3 gates
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check
GOWORK=off golangci-lint run ./...
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx vet ./...
```

All three commands pass with `0 issues.`.

### Step 2: Create a temporary file with 6 deliberate mistakes

Create a throwaway file `internal/datasets/demo_violations.go` that breaks six different rules at once:

```go title="internal/datasets/demo_violations.go (temporary lab file)"
package datasets

import (
    "context"
    "fmt"
    "log"
    "log/slog"
    "net/http"
    "os"
)

func brokenDemo(ctx context.Context, logger *slog.Logger) {
    // 1. Forbidden import: stdlib "log" (depguard: one-way-to-log)
    log.Println("starting broken demo")

    // 2. Forbidden call: os.Getenv (forbidigo)
    secret := os.Getenv("API_SECRET")

    // 3. Forbidden call: fmt.Println (forbidigo)
    fmt.Println("secret loaded:", secret != "")

    // 4. Bad slog call: missing Context, dynamic capitalized msg, untyped camelCase key (sloglint)
    logger.Info("Created Dataset "+secret, "datasetId", "123")

    // 5. Hand-written SQL paging (dx vet: sqlpaging)
    _ = "SELECT id, title FROM datasets ORDER BY created_at DESC LIMIT $1 OFFSET $2"

    // 6. Starting own HTTP server instead of bootstrap.Run (dx vet: ownserver)
    _ = http.ListenAndServe(":9999", nil)
}
```

### Step 3: Run `golangci-lint` and read what it tells you

```bash
GOWORK=off golangci-lint run ./internal/datasets
```

Here is the **real output** from `golangci-lint`:

```text
internal/datasets/demo_violations.go:6:2: import 'log' is not allowed from list 'one-way-to-log': log with log/slog and a *Context method (depguard)
    "log"
    ^
internal/datasets/demo_violations.go:17:12: use of `os.Getenv` forbidden because "read configuration through platform/config (a field in the config struct), so it is typed, documented and validated at boot" (forbidigo)
    secret := os.Getenv("API_SECRET")
              ^
internal/datasets/demo_violations.go:20:2: use of `fmt.Println` forbidden because "a service writes to its logger, not to stdout" (forbidigo)
    fmt.Println("secret loaded:", secret != "")
    ^
internal/datasets/demo_violations.go:29:6: G114: Use of net/http serve function that has no support for setting timeouts (gosec)
    _ = http.ListenAndServe(":9999", nil)
        ^
internal/datasets/demo_violations.go:23:9: InfoContext should be used instead (sloglint)
    logger.Info("Created Dataset "+secret, "datasetId", "123")
           ^
```

Notice how friendly the messages are: every finding tells you **not just what is banned, but the exact DX replacement
to use instead** (`log/slog`, `platform/config`, `InfoContext`).

### Step 4: Run `dx vet` and catch the semantic violations

Now run the custom DX analyzers on the same file:

```bash
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx vet ./internal/datasets
```

Real output:

```text
.../internal/datasets/demo_violations.go:26:6: hand-written SQL paging: page with dxsql Query.Paged(ctx, paging.Request), or Query.Keyset for deep lists (one way to page)
.../internal/datasets/demo_violations.go:29:6: service starts its own server (http.ListenAndServe): return the handler from bootstrap.Spec.Wire; bootstrap.Run serves it with readiness, drain and the shutdown budget
exit status 3
```

`golangci-lint` alone did not flag line 26 (`SELECT ... LIMIT $1 OFFSET $2`) because no forbidden package was imported.
`dx vet`'s `sqlpaging` analyzer understood the SQL string itself and caught it immediately!

### Step 5: Try to bypass the kit (and watch it catch you!)

What if someone tries to silence the kit by editing `.golangci.yml` or writing lazy `//dxvet:allow` comments? Try both:

#### Bypass attempt A: Commenting out a linter in `.golangci.yml`

Open `.golangci.yml`, comment out `- forbidigo`, and run:

```bash
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check
```

Real output:

```text
dx: .golangci.yml differs from the enforcement kit of this SDK version: run `dx lint config` and commit the result
exit status 1
```

CI fails immediately. Undo that edit (`git checkout .golangci.yml`).

#### Bypass attempt B: Lazy or stale `//dxvet:allow` directives

Try adding two bad directives inside a temporary function:

```go
// Missing a reason — rejected!
//dxvet:allow sqlpaging
_ = "SELECT id FROM datasets LIMIT $1 OFFSET $2"

// Stale directive on a query that no longer uses LIMIT/OFFSET — rejected!
//dxvet:allow sqlpaging query was already migrated to Query.Paged
_ = "SELECT id FROM datasets WHERE status = $1"
```

Run `dx vet`:

```text
.../demo_allow.go:4:2: //dxvet:allow sqlpaging needs a reason: say why this exception still exists
.../demo_allow.go:7:2: //dxvet:allow sqlpaging suppresses nothing here: delete it (the exception list only shrinks)
exit status 3
```

Every exception must state **why** it exists, and the moment the underlying code is fixed, `dx vet` forces you to
delete the directive in the same commit!

### Step 6: How legitimate exceptions work (the Ratchet)

Sometimes a file has a genuine, temporary reason to bypass one rule — for example, in `examples/dx-datasets-go/`, our
**local-only** mock token server (`cmd/devauth/main.go`, which is never deployed to production) needs `golang-jwt/jwt`
to mint fake RS256 tokens and `srv.ListenAndServe()` to listen on `:8091`.

Here is how the kit handles genuine exceptions cleanly without weakening rules for the rest of the repo:

1. **For `golangci-lint` — the Ratchet block:** Edit **only** between `# BEGIN dx-lint-ratchet` and
   `# END dx-lint-ratchet` in `.golangci.yml`. `dx lint config -check` preserves this block while verifying every other
   line of `.golangci.yml` matches the SDK kit:

   ```yaml title=".golangci.yml (the only section a service may edit)"
   # BEGIN dx-lint-ratchet
   - path: cmd/devauth/main\.go
     linters: [depguard, gosec] # reason: local learning RS256/JWKS mock issuer; never deployed in production
   # END dx-lint-ratchet
   ```

2. **For `dx vet` — a reasoned `//dxvet:allow` comment on the single line:**

   ```go title="cmd/devauth/main.go"
   if err := srv.ListenAndServe(); err != nil { //dxvet:allow ownserver local learning mock OIDC issuer; never deployed as a DX service
   ```

Meanwhile, the actual DX service (`cmd/server/` and `internal/datasets/`) has **zero ratchet entries and zero
`//dxvet:allow` comments**!

### Step 7: Clean up the lab file and verify green gates

Delete the throwaway file and confirm every check returns clean:

```bash
rm -f internal/datasets/demo_violations.go

GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check
GOWORK=off golangci-lint run ./...
GOWORK=off go run github.com/datakaveri/dx-common-go/cmd/dx vet ./...
```

Output: `0 issues.` and exit code `0` across all three commands.

Next: let's run our 11-step Go CLI client against live PostgreSQL, MinIO, and RabbitMQ to test everything end to end in
[Part 8 — Go CLI Client, End-to-End Testing & Recap](08-client-and-testing.md).
