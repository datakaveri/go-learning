---
title: "DX Dataset Vault Tutorial — 6. OpenAPI Drift Guard & DX Audit Trail"
sidebar_label: "6. OpenAPI & Audit Trail"
description: Add embedded OpenAPI 3.0 validation, Swagger UI at /docs, AssertNoDrift policy checks against x-dx-authz, and DX audit records over RabbitMQ.
---

# OpenAPI Drift Guard & DX Audit Trail

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status, or read the
official [OpenAPI Documents & Request Checks](https://datakaveri.github.io/dx-common-go-docs/next/openapi) reference in
`dx-common-go-docs`.
:::

Before we ship a Data Exchange service, two platform-wide governance contracts tie your service into the wider DX
ecosystem:

1. **OpenAPI contract + drift guard:** Your `openapi.yaml` drives interactive `/docs`, runtime request validation,
   *and* the API Gateway's authorization manifest — and a unit test fails CI if your Go routes ever disagree with
   `openapi.yaml`.
2. **DX audit trail:** Every write or download emits a structured `user_activity_audit_log` record so platform auditors
   can answer *"who published or downloaded dataset X, from which organisation, and when?"* (see
   [Audit Events](https://datakaveri.github.io/cdpg-docs/docs/flows/audit-events)).

## 1. OpenAPI 3.0, `x-dx-authz`, and `AssertNoDrift`

In DX, every operation in `openapi.yaml` declares an **`operationId`** and an **`x-dx-authz`** block stating its exact
authentication and authorization rule (see also [Keeping a library inside](../library-boundaries.md)):

```yaml title="openapi.yaml (excerpt)"
paths:
  /dx/v1/datasets:
    post:
      operationId: createDataset
      summary: Register a new draft dataset under the caller's organisation
      x-dx-authz:
        authentication: required
        authorization: role
        roles: [provider, cos_admin]
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [title, category]
              properties:
                title:
                  type: string
                  minLength: 3
                  maxLength: 160
                category:
                  type: string
                  enum: [mobility, environment, energy, weather]
```

Embed `openapi.yaml` alongside your migrations in `embed.go` (`//go:embed openapi.yaml`), then pass
`OpenAPI: doc.Mount(openapi.FromConfig(app.Cfg.OpenAPI))` to `httpx.NewRouter`:

- **`GET /docs/`** serves interactive Swagger UI automatically (when `openapi.swagger_ui_enabled: true`).
- **`GET /docs/openapi.json`** serves the compiled JSON spec.
- **`openapi.validate_requests: true`** validates every incoming request body and parameter against `openapi.yaml` and
  renders failures in the DX error shape (`urn:dx:as:InvalidParamValue`).

### Catch route-vs-spec drift in `go test`

How do you guarantee a developer never adds a Go route (or changes `httpx.Roles(...)`) without updating `openapi.yaml`?
Write this 12-line test in `internal/datasets/service_test.go`:

```go title="internal/datasets/service_test.go (AssertNoDrift)"
func TestOpenAPIManifestMatchesRouterWithNoDrift(t *testing.T) {
    compiled, err := manifest.FromOpenAPIData(dxdatasets.OpenAPISpec, manifest.CompileOptions{
        Service:  "dx-datasets-go",
        Revision: "tutorial",
    })
    if err != nil {
        t.Fatalf("compile OpenAPI manifest: %v", err)
    }

    svc := datasets.NewService(nil, nil, storage.NewMemory(), slog.New(slog.DiscardHandler))
    h := datasets.NewHandler(svc)

    // Fails if any route lacks OpID, any OpenAPI operation lacks x-dx-authz,
    // or the route's role/auth posture disagrees with openapi.yaml.
    drift.AssertNoDrift(t, compiled, h.Routes())
}
```

Try deleting one role from `openapi.yaml` or omitting `httpx.OpID(...)` on a route — `go test` immediately tells you
which operation drifted and why!

## 2. DX Audit Trail (`platform/audit` + `drivers/amqp`)

Add RabbitMQ (`rabbitmq:3.13-management-alpine`) to `compose.yaml`, opt into `drivers/amqp` via CLI, enable
`events: rabbitmq` (`exchange: auditing`) in `config.yaml`, and wire `audit.Middleware` once in `cmd/server/main.go`:

```bash
# From GitHub (dev-next today, or @v1.0.0 once tagged):
go get github.com/datakaveri/dx-common-go/drivers/amqp@dev-next

# Or against a local dx-common-go checkout (no manual go.mod editing):
go mod edit -require=github.com/datakaveri/dx-common-go/drivers/amqp@v0.0.0
go mod edit -replace=github.com/datakaveri/dx-common-go/drivers/amqp=../../../cdpg-claude/dx-common-go/drivers/amqp
go mod tidy
```

```go title="cmd/server/main.go (complete final server)"
package main

import (
    "context"
    "net/http"

    "github.com/datakaveri/dx-common-go/drivers/amqp"
    s3driver "github.com/datakaveri/dx-common-go/drivers/s3"
    "github.com/datakaveri/dx-common-go/platform/audit"
    "github.com/datakaveri/dx-common-go/platform/bootstrap"
    "github.com/datakaveri/dx-common-go/platform/config"
    httpx "github.com/datakaveri/dx-common-go/platform/http"
    "github.com/datakaveri/dx-common-go/platform/http/openapi"
    "github.com/datakaveri/dx-common-go/platform/observability/metrics"
    "github.com/datakaveri/dx-common-go/platform/profile"

    dxdatasets "github.com/datakaveri/dx-datasets-go"
    "github.com/datakaveri/dx-datasets-go/internal/datasets"
)

type Config struct {
    config.Base `mapstructure:",squash"`
}

func main() {
    bootstrap.Run(bootstrap.Spec[Config]{
        Name:    "dx-datasets-go",
        Profile: profile.DX().With(amqp.RabbitMQ, s3driver.MinIO),
        Deps: func(*Config) bootstrap.Deps {
            return bootstrap.Deps{
                Migrations: bootstrap.Migrations(
                    dxdatasets.Migrations,
                    "migrations",
                    "schema_migrations_dx_datasets",
                ),
            }
        },
        Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
            doc, err := openapi.Load(dxdatasets.OpenAPISpec)
            if err != nil {
                return nil, err
            }

            auditor := audit.New(app.Events(), audit.Config{
                Exchange:   "auditing",
                RoutingKey: "user.action",
            }, app.Logger)

            svc := datasets.NewService(
                app.Database(),
                app.Transactions(),
                app.Storage(),
                app.Logger,
            )
            handler := datasets.NewHandler(svc)

            return httpx.NewRouter(
                httpx.RouterSpec{
                    Base:       "/dx/v1",
                    URNs:       "datasets",
                    App:        app,
                    Metrics:    metrics.Handler(),
                    OpenAPI:    doc.Mount(openapi.FromConfig(app.Cfg.OpenAPI)),
                    Middleware: []func(http.Handler) http.Handler{audit.Middleware(auditor, "dx-datasets-go")},
                },
                handler.Routes()...,
            ), nil
        },
    })
}
```

Inside any handler that should be audited (`create`, `publish`, `uploadFile`, `downloadFile`), you write **one line**:

```go
audit.SetAction(ctx, "CREATE_DATASET")
```

`audit.Middleware` fills in the caller's `userId`, `orgId`, `orgName`, `role`, `requestId`, `ipAddress`, `api`, and
`method` automatically, and publishes the JSON record asynchronously **only on 2xx responses** so an audit broker
outage never slows down or breaks a user's request!

*(Note: in a full DX cluster where the control plane owns a separate `/internal` RabbitMQ virtual host for auditing,
services call `audit.Open(cfg.Auditing, app.Logger)` instead of `audit.New(app.Events(), ...)` — importing
`drivers/amqp` automatically registers the AMQP opener for `audit.Open`.)*

Next: how does the platform guarantee every service on the team actually follows these rules instead of quietly
importing `gin`, `zap`, or `os.Getenv`? Let's get hands-on with the **DX Enforcement Kit** in
[Part 7 — Hands-On: The DX Enforcement Kit in Action](07-enforcement-kit-hands-on.md).
