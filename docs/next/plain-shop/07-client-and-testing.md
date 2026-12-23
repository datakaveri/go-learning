---
title: "Plain Shop Tutorial — 7. Go CLI Client & End-to-End Testing"
sidebar_label: "7. Go Client & Testing"
description: Build a plain Go command-line client that orders products, verify PostgreSQL, JWT/Keycloak, RabbitMQ, and Redis live, and run fast unit tests.
---

# Go CLI Client & End-to-End Testing

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status.
:::

Rather than spending hours building a browser UI just to test our API, let's write a small, clean Go **CLI**
(Command-Line Interface) client using only Go's standard `net/http` library.

Our client (`cmd/client/main.go`) exercises every single layer we built:

1. Checks `/healthz/ready` (verifying **PostgreSQL**, **RabbitMQ**, and **Redis** are all up).
2. Lists the 4 seeded products from `GET /api/products` and warms the Redis product cache (`GET /api/products/{id}` x2).
3. Confirms an unauthenticated `POST /api/orders` is rejected with `401 Unauthorized`.
4. Fetches a **customer** JWT and an **admin** JWT (from `cmd/devauth` or from real **Keycloak**).
5. Confirms a customer attempting `PATCH /api/products/{id}/stock` is rejected with `403 Forbidden`.
6. Places an order for 2 Mechanical Keyboards (`201 Created`, initial status `"placed"`).
7. Polls `GET /api/orders/{id}` until the RabbitMQ fulfillment consumer confirms it (`status == "confirmed"`).
8. Reads `GET /api/products/prod-keyboard` to prove inventory decreased (`15 -> 13`) **and** Redis cache invalidation
   worked immediately after commit.
9. Restocks `+2` units with the admin JWT (`13 -> 15`).

## 1. Write the Go client

Here is the core flow from `examples/plain-shop-go/cmd/client/main.go` (using standard library `net/http` and
`encoding/json` only — zero external dependencies):

```go title="cmd/client/main.go (core order & verification flow)"
// 6. Place an order as Alice (201 Created).
status, body, err := c.do(http.MethodPost, "/api/orders", customerToken, map[string]any{
    "productId": productID,
    "quantity":  quantity,
})
if err != nil || status != http.StatusCreated {
    return fmt.Errorf("place order failed: status=%d err=%v body=%s", status, err, body)
}
var created order
if err := json.Unmarshal(body, &created); err != nil {
    return fmt.Errorf("decode order: %w", err)
}
fmt.Printf("   Created order %s: status=%s total=$%.2f customer=%s\n",
    created.ID, created.Status, float64(created.TotalCents)/100, created.CustomerEmail)

// 7. Poll GET /api/orders/{id} until the RabbitMQ fulfillment consumer confirms it.
confirmed, err := waitForConfirmation(c, customerToken, created.ID, 5*time.Second)
if err != nil {
    return err
}
fmt.Printf("   Order %s is now %q!\n", confirmed.ID, confirmed.Status)
```

The client supports both token sources via `-auth-mode`:

- **`-auth-mode devauth`** (default): calls `POST http://localhost:8090/token` on `cmd/devauth`.
- **`-auth-mode keycloak`**: sends a standard **OAuth 2.0** password grant form to
  `POST http://localhost:8081/realms/shop/protocol/openid-connect/token`.

Read the full client in `examples/plain-shop-go/cmd/client/main.go`.

## 2. Run the full stack end to end

Open three terminals in `examples/plain-shop-go/`:

```bash
# Terminal 1: start PostgreSQL 16, RabbitMQ 3.13, and Redis 7, then start devauth
docker compose up -d --wait
go run ./cmd/devauth
```

```bash
# Terminal 2: verify the resolved stack, then start Plain Shop
DX_BOOT_MODE=config-check go run ./cmd/server
go run ./cmd/server
```

```bash
# Terminal 3: run the Go client!
go run ./cmd/client
```

*(If port `8080` is already in use on your machine, override it with `SERVER_PORT=18080 go run ./cmd/server` and
`go run ./cmd/client -api http://localhost:18080`.)*

### What you see from `cmd/client`

```text
1. Checking /healthz/ready ...
   OK (200): {"status":"up","checks":[{"name":"postgres","status":"up","took":"1ms"},{"name":"rabbitmq","status":"up","took":"0s"},{"name":"redis","status":"up","took":"0s"}]}
2. Listing seeded products (GET /api/products) ...
   - prod-mug       Ceramic Coffee Mug     $16.50 (stock: 40)
   - prod-lamp      LED Desk Lamp          $34.99 (stock: 10)
   - prod-keyboard  Mechanical Keyboard    $89.99 (stock: 15)
   - prod-hub       USB-C 7-in-1 Hub       $45.00 (stock: 25)
   Warming product cache (GET /api/products/prod-keyboard x2) ...
3. Trying to place an order without a JWT (expect 401) ...
   Blocked as expected (401): {"code":"ERR_UNAUTHORIZED","detail":"missing Authorization header","status":401,"title":"Unauthorized","type":"about:blank"}
4. Fetching customer and admin JWTs via devauth ...
5. Trying admin restock with a customer JWT (expect 403) ...
   Blocked as expected (403): {"code":"ERR_FORBIDDEN","detail":"you do not have access to this resource","status":403,"title":"Forbidden","type":"about:blank"}
6. Placing order as Alice for 2 x prod-keyboard (POST /api/orders) ...
   Created order ord-krbhpsooi6: status=placed total=$179.98 customer=alice@example.com
7. Waiting for RabbitMQ fulfillment consumer to confirm the order ...
   Order ord-krbhpsooi6 is now "confirmed"!
8. Checking updated product stock (verifies Redis cache invalidation) ...
   Stock decreased cleanly: 15 -> 13
9. Restocking +2 units using admin JWT (PATCH /api/products/prod-keyboard/stock) ...
   Restocked cleanly: 13 -> 15

ALL CHECKS PASSED
```

### What you see in the server logs

Look at Terminal 2 while the client runs — notice the cache speedup (`8.4ms` → `0.7ms`), the automatic `request_id` and
`user_id` correlation on HTTP lines, and the `topic`/`group`/`event_id` correlation on RabbitMQ consumer lines:

```text
level=INFO msg="migrations applied" table=schema_migrations_plain_shop version=2
level=INFO msg=started boot=128.3ms http=:8080 readiness_critical="[postgres redis rabbitmq]" close_order="[events: rabbitmq cache: redis database: postgres observability]"
level=INFO msg="consumer connected" queue=fulfillment.order.placed
level=INFO msg=request method=GET path=/api/products/prod-keyboard status=200 duration_ms=8.4 request_id=f8c96337-...
level=INFO msg=request method=GET path=/api/products/prod-keyboard status=200 duration_ms=0.7 request_id=cef720e4-...
level=INFO msg="route denied on role" request_id=2e4ca44e-... user_id=user-alice path=/api/products/prod-keyboard/stock required=[admin] held=[customer]
level=INFO msg="fulfillment received order" topic=order.placed group=fulfillment event_id=ord-krbhpsooi6 order_id=ord-krbhpsooi6 product_name="Mechanical Keyboard" customer_email=alice@example.com quantity=2
level=INFO msg="order placed" request_id=422bf1b9-... user_id=user-alice order_id=ord-krbhpsooi6 product_id=prod-keyboard quantity=2 total_cents=17998
level=INFO msg="order confirmed and receipt dispatched" topic=order.placed group=fulfillment event_id=ord-krbhpsooi6 order_id=ord-krbhpsooi6 customer_email=alice@example.com
level=INFO msg=request method=POST path=/api/orders status=201 duration_ms=18.3 request_id=422bf1b9-... user_id=user-alice
```

Now press `Ctrl+C` in Terminal 2 and watch the clean reverse-order shutdown (`http` → `workers` → `rabbitmq` → `redis`
→ `postgres`):

```text
level=INFO msg="shutting down" cause="stop signal"
level=INFO msg="http drained" took=110.9µs
level=INFO msg="workers stopped" took=8.6µs
level=INFO msg=closed name="events: rabbitmq" took=3.1ms
level=INFO msg=closed name="cache: redis" took=53.4µs
level=INFO msg=closed name="database: postgres" took=142.3µs
level=INFO msg=closed name=observability took=994ns
level=INFO msg=stopped took=3.7ms
```

You can also inspect RabbitMQ at `http://localhost:15672` (`guest` / `guest`), inspect Redis keys with
`docker compose exec redis redis-cli KEYS "plain-shop:*"`, or test with real Keycloak:

```bash
docker compose --profile keycloak up -d
# Restart server with STACK_IDENTITY=keycloak (see Part 4), then run:
go run ./cmd/client -auth-mode keycloak -auth-url http://localhost:8081/realms/shop
```

When you are done experimenting, stop and remove all Docker containers:

```bash
docker compose --profile keycloak down -v
```

## 3. Fast unit & route tests (zero containers)

Because `dx-common-go` keeps your handlers free of framework types and ships `cache.NewMemory()` and
`events.NewMemory()`, your validation, HTTP auth/role gates, cache hit/invalidation, and event contracts run in
milliseconds with zero Docker containers:

```go title="internal/shop/service_test.go (excerpt)"
func TestProductCacheGetOrLoadAndInvalidate(t *testing.T) {
    productCache := newTestCache(t)
    ctx := context.Background()

    loads := 0
    loadProduct := func(_ context.Context) (shop.Product, error) {
        loads++
        return shop.Product{ID: "prod-keyboard", Name: "Mechanical Keyboard", Stock: 15 - loads}, nil
    }

    first, _ := cache.GetOrLoad(ctx, productCache, "prod-keyboard", loadProduct)
    second, _ := cache.GetOrLoad(ctx, productCache, "prod-keyboard", loadProduct)
    if loads != 1 || first.Stock != second.Stock {
        t.Fatalf("expected 1 DB load and cached stock %d, got loads=%d second=%d", first.Stock, loads, second.Stock)
    }

    _ = productCache.Delete(ctx, "prod-keyboard")
    reloaded, _ := cache.GetOrLoad(ctx, productCache, "prod-keyboard", loadProduct)
    if loads != 2 || reloaded.Stock != 13 {
        t.Fatalf("expected 2nd load with fresh stock 13, got loads=%d stock=%d", loads, reloaded.Stock)
    }
}
```

Run the suite with Go's race detector:

```bash
GOWORK=off go test -race -count=1 -v ./...
```

## 4. Recap: what you wrote vs what the SDK handled

| What you wrote (your domain) | What `dx-common-go` handled automatically |
|---|---|
| 2 SQL migration files (`0001_schema`, `0002_seed_products`) | Schema version tracking, locking, and start-up execution |
| `Product`, `Order`, `OrderPlaced` structs | Typed SQL scanning, JSON encoding/decoding, RFC 9457 error formatting |
| `Service` rules (`GetProduct`, `PlaceOrder`, `Restock`, `HandleOrderPlaced`) | Connection pooling, transaction propagation on `ctx`, panic rollback, `AfterCommit` hooks |
| Route table (`Public()`, `Roles("admin")`, `httpx.Actor`) | RS256 JWKS fetching/caching, `iss`/`aud`/`exp` validation, `401`/`403` enforcement, CORS, timeouts, body limits |
| `OrderPlacedTopic.Publish` & `.Subscribe` | RabbitMQ exchange/queue setup, publisher confirms, retries, DLQ, `STACK_EVENTS=memory` swap |
| `cache.GetOrLoad` & `productCache.Delete` | Redis pooling, `plain-shop:products:*` prefixing, singleflight stampede protection, fallback on Redis outage, `STACK_CACHE=memory` swap |
| ~75-line `cmd/server/main.go` | Config loading + `config-check`, structured `slog` correlation, `/healthz/live`, `/healthz/ready`, `/metrics`, ordered graceful shutdown |

## Where to go next

- Want to understand how profiles, drivers, and boot waves work under the hood? Read
  [The stack and profiles](../stack.md).
- Ready to build a **Data Exchange (DX) service** using `profile.DX()` (DX response envelopes, `urn:dx` errors,
  organisation isolation, MinIO/S3 file exchange, OpenAPI drift checks, and DX audit records)? Continue with
  [Tutorial 2: Build a DX Service (Dataset Vault)](../dx-datasets/01-overview.md).
