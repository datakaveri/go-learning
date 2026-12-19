# plain-shop-go

`plain-shop-go` is the runnable reference application for the **Build a Plain E-Commerce API** tutorial on `go-learning`
(`docs/next/plain-shop/`), built against `dx-common-go`'s `dev-next` branch.

It demonstrates:

- `profile.Plain()` with plain JSON responses and RFC 9457 `application/problem+json` errors;
- embedded SQL schema and seed migrations on PostgreSQL (`platform/database/sql`);
- atomic inventory updates with row locking (`ForUpdate`) and post-commit hooks (`dxsql.AfterCommit`);
- JWT verification (`stack.identity: oidc` or `keycloak`), embedded `httpx.Actor`, and `httpx.Roles("admin")`;
- asynchronous order confirmation over RabbitMQ using the opt-in `drivers/amqp` module;
- hot product read caching on Redis using the opt-in `drivers/redis` module, `cache.GetOrLoad`, and post-commit cache
  invalidation;
- a small Go command-line client (`cmd/client`) that tests every route end to end.

## Run locally

```bash
# 1. Start PostgreSQL, RabbitMQ, and Redis
docker compose up -d --wait

# 2. Start the local RS256/JWKS token helper in terminal 1
go run ./cmd/devauth

# 3. Inspect the resolved SDK stack, then start the server in terminal 2
DX_BOOT_MODE=config-check go run ./cmd/server
go run ./cmd/server

# 4. Run the Go client in terminal 3
go run ./cmd/client
```

Run the exact same binary without RabbitMQ or Redis using in-memory drivers:

```bash
STACK_CACHE=memory STACK_EVENTS=memory go run ./cmd/server
```

To run with a real Keycloak container instead of `cmd/devauth`:

```bash
docker compose --profile keycloak up -d
STACK_IDENTITY=keycloak \
KEYCLOAK_JWKS_URL=http://localhost:8081/realms/shop/protocol/openid-connect/certs \
KEYCLOAK_ISSUER=http://localhost:8081/realms/shop \
KEYCLOAK_AUDIENCE=shop-api \
go run ./cmd/server

go run ./cmd/client -auth-mode keycloak -auth-url http://localhost:8081/realms/shop
```

The `replace` lines in `go.mod` point to the local `dx-common-go` (`dev-next`) checkout while `v1.0.0` promotion is
pending. Remove them and pin `v1.0.0` once released.
