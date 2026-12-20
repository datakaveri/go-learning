# dx-datasets-go

`dx-datasets-go` is the runnable reference service for the **Build a DX Platform Service** tutorial on `go-learning`
(`docs/next/dx-datasets/`), built against `dx-common-go`'s `dev-next` branch using `profile.DX()`.

It demonstrates:

- `profile.DX()` with automatic DX response envelopes (`{type, title, detail, result, paginationInfo}`) and `urn:dx`
  error types;
- DX identity (`stack.identity: dx`), `platform/profile/dxaccess` roles (`provider`, `consumer`, `cos_admin`), and
  multi-organisation isolation (`in.Actor.Org`);
- strict list contracts (`platform/paging`, `platform/filter`, `dxsql.ListSchema`);
- MinIO/S3 file uploads and streaming downloads via the opt-in `drivers/s3` module (`httpx.HandleRaw` +
  `httpx.Streaming()`);
- embedded OpenAPI 3.0 validation, Swagger UI at `/docs`, and `drift.AssertNoDrift` testing against `x-dx-authz`;
- DX audit event publishing via `platform/audit` and the opt-in `drivers/amqp` module;
- the DX enforcement kit (`.golangci.yml` via `dx lint config`, plus `dx vet`).

## Run locally

```bash
# 1. Start PostgreSQL, MinIO (with auto-created "datasets" bucket), and RabbitMQ
docker compose up -d --wait

# 2. Start the local DX RS256/JWKS helper in terminal 1
go run ./cmd/devauth

# 3. Inspect the resolved DX stack, then start the server in terminal 2
DX_BOOT_MODE=config-check go run ./cmd/server
go run ./cmd/server

# 4. Run the Go CLI client in terminal 3
go run ./cmd/client
```

Run the exact same binary without MinIO or RabbitMQ using in-memory drivers:

```bash
STACK_STORAGE=memory STACK_EVENTS=memory go run ./cmd/server
```

The `replace` lines in `go.mod` point to the local `dx-common-go` (`dev-next`) checkout while `v1.0.0` promotion is
pending. Remove them and pin `v1.0.0` once released.
