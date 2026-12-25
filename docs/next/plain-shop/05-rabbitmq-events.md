---
title: "Plain Shop Tutorial — 5. Why RabbitMQ? Asynchronous Order Events"
sidebar_label: "5. Why RabbitMQ? Async Events"
description: Understand the real e-commerce business problem that calls for RabbitMQ, then add typed events with drivers/amqp and dxsql.AfterCommit.
---

# Why RabbitMQ? Asynchronous Order Events

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status, or read
[SDK Architecture](https://datakaveri.github.io/dx-common-go-docs/next/architecture) and
[ADR-0007 (Nested Driver Modules)](https://datakaveri.github.io/dx-common-go-docs/next/decisions/nested-driver-modules)
in `dx-common-go-docs` for why `drivers/amqp` lives in its own opt-in Go module.
:::

Up to this point, Plain Shop only uses PostgreSQL and JWT authentication. So why add a **message broker** (a dedicated
server that stores and delivers event messages between parts of a system) like **RabbitMQ** at all?

Never add infrastructure just to check a box. Add it when a real business requirement makes the simpler design break.

## 1. The business problem: what happens after "Buy"?

In a real store, saving the row in `orders` is only step one. As soon as Alice buys a keyboard, three more things need
to happen:

1. **Send an order confirmation email** with her receipt.
2. **Tell the warehouse fulfillment system** to pack and ship 2 keyboards.
3. **Update daily sales analytics** (and later, maybe fraud checks or loyalty points).

What happens if you do all of that **synchronously** inside `POST /api/orders` (making Alice's browser or app wait
while you call the email server and warehouse API)?

~~~mermaid
flowchart LR
    subgraph Sync ["Synchronous checkout (fragile)"]
        direction LR
        A1["POST /api/orders"] --> B1["Save in Postgres<br/>(5 ms)"] --> C1["Call Email SMTP<br/>(800 ms · down!)"] --> D1["Call Warehouse<br/>(400 ms)"]
        C1 -.->|"500 Error! Stock already taken?"| A1
    end
~~~

Three things go wrong immediately:

- **Slow checkout:** A 5 ms database write turns into a 1–3 second spinner while third-party email and warehouse calls
  finish.
- **Fragile coupling:** If the email provider has a 30-second hiccup, checkout fails with `500 Internal Server Error`
  even though your database is completely healthy. Worse, if you already committed the order, Alice sees an error and
  clicks **Buy** twice!
- **Hard to extend:** Every time another team wants to react to new orders (invoicing, notifications, loyalty points),
  they have to edit your `PlaceOrder` function and risk breaking checkout.

### The event-driven solution

Split **recording the order** from **reacting to the order** using an **asynchronous event** over **RabbitMQ** (a
message broker speaking **AMQP** — Advanced Message Queuing Protocol):

~~~mermaid
flowchart LR
    A["POST /api/orders"] --> B["Postgres TX:<br/>lock stock + insert order<br/>(status = 'placed')"]
    B -->|"AfterCommit"| C["Publish order.placed<br/>to RabbitMQ (~2 ms)"]
    C -->|"201 Created immediately"| A
    C --> Q["Durable queue:<br/>fulfillment.order.placed"]
    Q --> W["Fulfillment consumer:<br/>send receipt + pack order<br/>status: 'placed' → 'confirmed'"]
~~~

Now:

- Checkout finishes in a few milliseconds and replies `201 Created` (`status: "placed"`).
- If the fulfillment worker restarts or the email server is down for a minute, **RabbitMQ holds the message safely on
  disk** and retries until it succeeds (or routes poison messages to a **DLQ** — Dead-Letter Queue — for inspection).
- Adding a brand-new analytics consumer next month requires **zero changes** to `PlaceOrder` — it just subscribes to
  `order.placed` with its own group name.

## 2. The dual-write trap (and how `dxsql.AfterCommit` solves it)

Before touching RabbitMQ, avoid the #1 beginner mistake with events:

```go
// WRONG: publishing INSIDE the transaction before COMMIT!
err := s.tx.Do(ctx, func(ctx context.Context) error {
    order, _ := s.orders.Insert(ctx, ...)
    OrderPlacedTopic.Publish(ctx, s.bus, evt) // <-- Danger!
    return someLaterError                     // <-- Transaction rolls back!
})
```

If you publish inside `s.tx.Do` and the transaction later rolls back (for instance, a serialization conflict or a
subsequent query failing), the warehouse already received an `order.placed` message for an order that **does not exist
in PostgreSQL**!

`dx-common-go` solves this cleanly with **`dxsql.AfterCommit(ctx, fn)`**:

- Any callback registered with `dxsql.AfterCommit` runs **only after `COMMIT` succeeds**.
- If the transaction rolls back or retries, the callback is automatically discarded and never fires.

*(Note: for mission-critical workflows where even a process crash in the millisecond between `COMMIT` and `Publish`
must never lose an event, `dx-common-go` also includes a built-in transactional outbox in `platform/events.Outbox`.
`dxsql.AfterCommit` keeps our beginner tutorial simple and clean while teaching the right boundary.)*

## 3. Add RabbitMQ to Docker and opt into `drivers/amqp`

### Step A: Add RabbitMQ to `compose.yaml`

Add the `rabbitmq` service (`rabbitmq:3.13-management-alpine` includes a handy web UI on port `15672` where you can see
exchanges and queues live):

```yaml title="compose.yaml (adding RabbitMQ)"
  rabbitmq:
    image: rabbitmq:3.13-management-alpine
    ports:
      - "5672:5672"
      - "15672:15672"
    healthcheck:
      test: ["CMD", "rabbitmq-diagnostics", "-q", "ping"]
      interval: 5s
      timeout: 5s
      retries: 10
```

Start it alongside PostgreSQL:

```bash
docker compose up -d --wait
```

### Step B: Opt into the `drivers/amqp` nested module

On `dx-common-go` `dev-next`, heavy infrastructure drivers live in **separate opt-in Go modules**
(`drivers/{amqp,redis,s3,elastic}`). Because Plain Shop only uses RabbitMQ, we add **only** `drivers/amqp` via `go get`
— AWS SDK, Elasticsearch, and Redis still stay completely out of our dependency graph:

```bash
# Pull drivers/amqp from GitHub (dev-next today, or @v1.0.0 once tagged):
go get github.com/datakaveri/dx-common-go/drivers/amqp@dev-next
```

<details>
<summary>Optional side note: working offline against a local <code>dx-common-go</code> checkout</summary>

Even if core `dx-common-go` uses a local `replace`, `go get` above works fine whenever `drivers/amqp` has no
unreleased local changes. If you are offline or developing against local edits inside `drivers/amqp`, point it at your
local checkout instead:

```bash
go mod edit -require=github.com/datakaveri/dx-common-go/drivers/amqp@v0.0.0
go mod edit -replace=github.com/datakaveri/dx-common-go/drivers/amqp=../../../cdpg-claude/dx-common-go/drivers/amqp
go mod tidy
```

</details>

### Step C: Enable `events: rabbitmq` in `config.yaml`

Keep your existing `identity:` setting from Part 4 and add `events: rabbitmq` plus the `rabbitmq:` block:

```yaml title="config.yaml (enabling RabbitMQ)"
stack:
  identity: keycloak # (or oidc if you are still using cmd/devauth)
  events: rabbitmq

rabbitmq:
  url: amqp://guest:guest@localhost:5672/
  exchange: plain-shop
```

## 4. Declare the typed topic, publisher, and consumer

### Step A: Define the typed topic in `internal/shop/models.go`

In `dx-common-go`, `events.NewTopic[T]` binds a topic name (`"order.placed"`) to a Go struct (`OrderPlaced`). Publisher
and consumer cannot disagree on the JSON shape:

```go title="internal/shop/models.go (adding OrderPlaced event)"
// OrderPlaced is the domain event published after an order commits in Postgres.
// Downstream consumers (receipts, warehouse fulfillment, analytics) react to it
// without slowing down the customer's checkout request.
type OrderPlaced struct {
    OrderID       string    `json:"orderId"`
    ProductID     string    `json:"productId"`
    ProductName   string    `json:"productName"`
    CustomerID    string    `json:"customerId"`
    CustomerEmail string    `json:"customerEmail"`
    Quantity      int       `json:"quantity"`
    TotalCents    int       `json:"totalCents"`
    PlacedAt      time.Time `json:"placedAt"`
}

// OrderPlacedTopic binds the routing name "order.placed" to the OrderPlaced
// struct so publisher and consumer agree on the payload shape at compile time.
var OrderPlacedTopic = events.NewTopic[OrderPlaced]("order.placed")
```

### Step B: Publish after commit and handle incoming events in `internal/shop/service.go`

Add `bus events.Bus` to `Service` (note: an **interface**, never an AMQP driver type!), schedule `Publish` via
`dxsql.AfterCommit` inside `PlaceOrder`, and add `HandleOrderPlaced`:

```go title="internal/shop/service.go (AfterCommit publish + consumer)"
// Inside PlaceOrder's s.tx.Do(...) callback, right after inserting the order:
return dxsql.AfterCommit(ctx, func(ctx context.Context) error {
    evt := OrderPlaced{
        OrderID:       order.ID,
        ProductID:     order.ProductID,
        ProductName:   productName,
        CustomerID:    order.CustomerID,
        CustomerEmail: order.CustomerEmail,
        Quantity:      order.Quantity,
        TotalCents:    order.TotalCents,
        PlacedAt:      order.CreatedAt,
    }
    // Using the order ID as the event ID lets consumers deduplicate retries.
    if pubErr := OrderPlacedTopic.Publish(ctx, s.bus, evt, events.WithID(order.ID)); pubErr != nil {
        s.log.ErrorContext(ctx, "failed to publish order.placed event",
            slog.String("order_id", order.ID),
            dxlog.Err(pubErr),
        )
    }
    return nil
})
```

Now write the fulfillment consumer. Notice why we filter on `dxsql.Eq("status", OrderStatusPlaced)`: RabbitMQ provides
**at-least-once delivery** (if a worker crashes just before acknowledging a message, the broker delivers it again).
Filtering on `status = 'placed'` makes the update **idempotent** (running it twice produces the exact same result as
running it once):

```go title="internal/shop/service.go (HandleOrderPlaced consumer)"
// HandleOrderPlaced runs asynchronously whenever an order.placed event arrives
// from the event bus (RabbitMQ in production, or in-memory during tests).
func (s *Service) HandleOrderPlaced(ctx context.Context, evt OrderPlaced) error {
    s.log.InfoContext(ctx, "fulfillment received order",
        slog.String("order_id", evt.OrderID),
        slog.String("product_name", evt.ProductName),
        slog.String("customer_email", evt.CustomerEmail),
        slog.Int("quantity", evt.Quantity),
    )

    _, err := s.orders.Update(ctx,
        map[dxsql.Column]any{"status": OrderStatusConfirmed},
        dxsql.Eq("id", evt.OrderID),
        dxsql.Eq("status", OrderStatusPlaced),
    )
    if err != nil {
        return fmt.Errorf("confirm order %s: %w", evt.OrderID, err)
    }

    s.log.InfoContext(ctx, "order confirmed and receipt dispatched",
        slog.String("order_id", evt.OrderID),
        slog.String("customer_email", evt.CustomerEmail),
    )
    return nil
}
```

### Step C: Register `amqp.RabbitMQ` and subscribe in `cmd/server/main.go`

Add `amqp.RabbitMQ` to the profile and call `OrderPlacedTopic.Subscribe(...)` in `Wire`:

```go title="cmd/server/main.go (after adding RabbitMQ)"
package main

import (
    "context"
    "net/http"

    "github.com/datakaveri/dx-common-go/drivers/amqp"
    "github.com/datakaveri/dx-common-go/platform/bootstrap"
    "github.com/datakaveri/dx-common-go/platform/config"
    httpx "github.com/datakaveri/dx-common-go/platform/http"
    "github.com/datakaveri/dx-common-go/platform/observability/metrics"
    "github.com/datakaveri/dx-common-go/platform/profile"

    plainshop "github.com/datakaveri/plain-shop-go"
    "github.com/datakaveri/plain-shop-go/internal/shop"
)

type Config struct {
    config.Base `mapstructure:",squash"`
}

func main() {
    bootstrap.Run(bootstrap.Spec[Config]{
        Name:    "plain-shop",
        Profile: profile.Plain().With(amqp.RabbitMQ),
        Deps: func(*Config) bootstrap.Deps {
            return bootstrap.Deps{
                Migrations: bootstrap.Migrations(
                    plainshop.Migrations,
                    "migrations",
                    "schema_migrations_plain_shop",
                ),
            }
        },
        Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
            svc := shop.NewService(
                app.Database(),
                app.Transactions(),
                app.Events(),
                app.Logger,
            )

            // Subscribe the fulfillment consumer before serving traffic.
            if err := shop.OrderPlacedTopic.Subscribe(
                app.Events(),
                "fulfillment",
                svc.HandleOrderPlaced,
            ); err != nil {
                return nil, err
            }

            handler := shop.NewHandler(svc)
            return httpx.NewRouter(
                httpx.RouterSpec{
                    Base:    "/api",
                    App:     app,
                    Metrics: metrics.Handler(),
                },
                handler.Routes()...,
            ), nil
        },
    })
}
```

## 5. What `drivers/amqp` just took off your plate

That entire RabbitMQ integration took ~20 lines of code. Behind the scenes, `drivers/amqp` handles:

- **Exchange, queue, and binding setup:** Declares the `plain-shop` topic exchange and the durable queue
  `fulfillment.order.placed` automatically.
- **Publisher confirms:** `Publish` waits for RabbitMQ to confirm the message is safely accepted, not merely written to
  a local TCP socket.
- **Standard wire envelope:** Wraps `OrderPlaced` in `{id, type, version, occurredAt, payload}` so every event is
  self-describing in logs and dead-letter queues.
- **Retries & Dead-Letter Queue (DLQ):** Returning an error from `HandleOrderPlaced` retries up to 5 times, then moves
  poison messages to `fulfillment.order.placed.dlq` instead of blocking the queue forever. Returning `events.ErrDrop`
  acknowledges noise immediately; `events.ErrQuarantine` routes undecodable business data straight to the DLQ.
- **Automatic readiness & shutdown ordering:** `/healthz/ready` now checks **both** `postgres` and `rabbitmq`. On
  `SIGTERM`, the SDK drains HTTP first, stops the RabbitMQ consumer, closes RabbitMQ, and finally closes PostgreSQL.
- **Correlated logs:** Every log line inside `HandleOrderPlaced` automatically includes `topic=order.placed`,
  `group=fulfillment`, and `event_id=ord-...`.

### Bonus superpower: zero-broker mode with `STACK_EVENTS=memory`

Because `Service` only talks to the `events.Bus` interface, you can run the **exact same compiled binary** without a
RabbitMQ container at all by setting one environment variable:

```bash
STACK_EVENTS=memory go run ./cmd/server
```

Events are delivered in-process, `/healthz/ready` automatically stops checking RabbitMQ, and your fulfillment flow
still works end to end.

Next: orders are now fast and resilient, but what happens when thousands of shoppers browse the same hot product page
at once? Let's add caching in [Part 6 — Why Redis? Caching Hot Product Reads](06-redis-caching.md).
