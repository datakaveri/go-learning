---
title: "Plain Shop Tutorial — 3. Catalog, Orders & Safe Inventory Transactions"
sidebar_label: "3. Catalog, Orders & Transactions"
description: Add product catalog endpoints, atomic inventory reservation with PostgreSQL row locks, and clean RFC 9457 plain JSON errors using dxsql and httpx.
---

# Catalog, Orders & Safe Inventory Transactions

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status.
:::

Now that PostgreSQL is running with our seeded `products` table, let's build the shop's core business logic:
browsing products, managing stock, and placing orders safely.

This chapter introduces three core pieces of `dx-common-go`:

- **`dxsql.Repo[T]`** (`platform/database/sql`): typed CRUD (Create, Read, Update, Delete) queries without writing
  repetitive `rows.Scan(...)` boilerplate or importing `pgx`.
- **`app.Transactions().Do(...)`**: **ACID** (Atomicity, Consistency, Isolation, Durability — all-or-nothing database
  guarantees) transactions carried automatically on `context.Context`.
- **`httpx.Handle`**: typed HTTP handlers that bind JSON bodies and URL path parameters, write plain JSON responses,
  and translate SDK errors into standard **RFC 9457** (`application/problem+json`) error responses.

## 1. Define the domain models

Create `internal/shop/models.go`. Each struct carries `db` tags (so `dxsql.Repo` knows the PostgreSQL column names) and
`json` tags (so `httpx.Handle` knows the JSON field names):

```go title="internal/shop/models.go"
// Package shop implements the product catalog, inventory transactions, order
// placement, and asynchronous fulfillment flow for the Plain Shop tutorial.
package shop

import "time"

// Order statuses mark where an order sits in its lifecycle.
const (
    OrderStatusPlaced    = "placed"
    OrderStatusConfirmed = "confirmed"
)

// Product is an item for sale in the catalog.
// Prices are stored in integer cents so currency arithmetic never suffers from
// floating-point rounding drift.
type Product struct {
    ID         string    `db:"id" json:"id"`
    SKU        string    `db:"sku" json:"sku"`
    Name       string    `db:"name" json:"name"`
    PriceCents int       `db:"price_cents" json:"priceCents"`
    Stock      int       `db:"stock" json:"stock"`
    CreatedAt  time.Time `db:"created_at" json:"createdAt"`
}

// Order records one customer's purchase of a product.
type Order struct {
    ID            string    `db:"id" json:"id"`
    ProductID     string    `db:"product_id" json:"productId"`
    CustomerID    string    `db:"customer_id" json:"customerId"`
    CustomerEmail string    `db:"customer_email" json:"customerEmail"`
    Quantity      int       `db:"quantity" json:"quantity"`
    TotalCents    int       `db:"total_cents" json:"totalCents"`
    Status        string    `db:"status" json:"status"`
    CreatedAt     time.Time `db:"created_at" json:"createdAt"`
}
```

## 2. Why placing an order needs a transaction and a row lock

Suppose only **1** Mechanical Keyboard is left in stock, and Alice and Bob click **Buy** at the exact same millisecond.
Without a database transaction and row lock, both requests can read `stock = 1`, both decide "great, there is enough
stock!", and both insert an order — overselling your inventory:

~~~mermaid
sequenceDiagram
    participant Alice
    participant Bob
    participant DB as PostgreSQL (stock = 1)

    Note over Alice,DB: Without FOR UPDATE row lock (BROKEN)
    Alice->>DB: SELECT stock FROM products WHERE id='prod-keyboard' (sees 1)
    Bob->>DB: SELECT stock FROM products WHERE id='prod-keyboard' (sees 1)
    Alice->>DB: UPDATE stock = 0 + INSERT order (succeeds)
    Bob->>DB: UPDATE stock = 0 + INSERT order (OVERSELLS!)

    Note over Alice,DB: With app.Transactions().Do + ForUpdate(false) (SAFE)
    Alice->>DB: BEGIN + SELECT ... FOR UPDATE (locks row, sees 1)
    Bob->>DB: BEGIN + SELECT ... FOR UPDATE (waits for Alice)
    Alice->>DB: UPDATE stock = 0 + INSERT order + COMMIT
    DB-->>Bob: Row unlocked (now sees 0)
    Bob->>DB: Stock 0 < 1 → ROLLBACK (HTTP 409 Conflict)
~~~

With `dx-common-go`, fixing this takes three lines:

1. Wrap the check, stock decrement, and order insert in `s.tx.Do(ctx, func(ctx context.Context) error { ... })`.
2. Lock the product row with `.ForUpdate(false)` (`SELECT ... FOR UPDATE`).
3. Call `s.products.UpdateByID` and `s.orders.Insert` with that same `ctx` — every `dxsql.Repo` method detects the
   transaction on `ctx` automatically! You never pass `*pgx.Tx` around.

## 3. Write the service layer

Create `internal/shop/service.go`. Notice that `Service` depends only on SDK interfaces (`dxsql.DB`, `dxsql.Manager`,
`*slog.Logger`) — zero third-party database driver imports:

```go title="internal/shop/service.go"
package shop

import (
    "context"
    "crypto/rand"
    "fmt"
    "log/slog"
    "strings"

    dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
    "github.com/datakaveri/dx-common-go/platform/errors"
)

// CreateProductInput carries the fields needed to add a new catalog item.
type CreateProductInput struct {
    SKU        string
    Name       string
    PriceCents int
    Stock      int
}

// PlaceOrderInput carries the validated order details together with the
// customer identity.
type PlaceOrderInput struct {
    ProductID     string
    Quantity      int
    CustomerID    string
    CustomerEmail string
}

// Service owns the shop's business rules. It depends only on SDK interfaces
// (dxsql.DB, dxsql.Manager, *slog.Logger) — never on pgx directly.
type Service struct {
    products *dxsql.Repo[Product]
    orders   *dxsql.Repo[Order]
    tx       dxsql.Manager
    log      *slog.Logger
}

// NewService constructs a Service wired to the platform database, transaction
// manager, and logger.
func NewService(db dxsql.DB, tx dxsql.Manager, log *slog.Logger) *Service {
    return &Service{
        products: dxsql.NewRepo[Product](db, dxsql.WithTable[Product]("products")),
        orders:   dxsql.NewRepo[Order](db, dxsql.WithTable[Order]("orders")),
        tx:       tx,
        log:      log,
    }
}

// ListProducts returns the catalog sorted alphabetically by name.
func (s *Service) ListProducts(ctx context.Context) ([]Product, error) {
    return s.products.All().Order(dxsql.Asc("name")).Limit(100).Find(ctx)
}

// GetProduct returns one product by ID, or a 404 NotFound error when absent.
func (s *Service) GetProduct(ctx context.Context, id string) (Product, error) {
    return s.products.Get(ctx, id)
}

// CreateProduct inserts a new item into the catalog.
func (s *Service) CreateProduct(ctx context.Context, in CreateProductInput) (Product, error) {
    sku := strings.TrimSpace(in.SKU)
    name := strings.TrimSpace(in.Name)
    if sku == "" {
        return Product{}, errors.Validation("sku is required")
    }
    if name == "" {
        return Product{}, errors.Validation("name is required")
    }
    if in.PriceCents <= 0 {
        return Product{}, errors.Validation("priceCents must be positive")
    }
    if in.Stock < 0 {
        return Product{}, errors.Validation("stock cannot be negative")
    }

    return s.products.Insert(ctx, map[dxsql.Column]any{
        "id":          "prod-" + strings.ToLower(rand.Text()[:8]),
        "sku":         sku,
        "name":        name,
        "price_cents": in.PriceCents,
        "stock":       in.Stock,
    })
}

// Restock adds delta units to an existing product inside a transaction so
// concurrent restocks and orders cannot overwrite each other's counts.
func (s *Service) Restock(ctx context.Context, productID string, delta int) (Product, error) {
    if delta <= 0 {
        return Product{}, errors.Validation("delta must be positive")
    }

    var updated Product
    err := s.tx.Do(ctx, func(ctx context.Context) error {
        p, err := s.products.Where(dxsql.Eq("id", productID)).ForUpdate(false).One(ctx)
        if err != nil {
            return err
        }
        updated, err = s.products.UpdateByID(ctx, p.ID, map[dxsql.Column]any{
            "stock": p.Stock + delta,
        })
        return err
    })
    if err != nil {
        return Product{}, err
    }

    s.log.InfoContext(ctx, "product restocked",
        slog.String("product_id", updated.ID),
        slog.Int("added", delta),
        slog.Int("stock", updated.Stock),
    )
    return updated, nil
}

// PlaceOrder reserves inventory and creates an order atomically.
func (s *Service) PlaceOrder(ctx context.Context, in PlaceOrderInput) (Order, error) {
    if strings.TrimSpace(in.ProductID) == "" {
        return Order{}, errors.Validation("productId is required")
    }
    if in.Quantity <= 0 {
        return Order{}, errors.Validation("quantity must be at least 1")
    }

    var order Order
    err := s.tx.Do(ctx, func(ctx context.Context) error {
        // Lock the product row until commit so two shoppers buying the last
        // item at the same millisecond cannot both succeed and oversell stock.
        product, err := s.products.Where(dxsql.Eq("id", in.ProductID)).ForUpdate(false).One(ctx)
        if err != nil {
            return err
        }
        if product.Stock < in.Quantity {
            return errors.Conflict(fmt.Sprintf(
                "only %d left in stock for %s", product.Stock, product.Name,
            ))
        }

        if _, err := s.products.UpdateByID(ctx, product.ID, map[dxsql.Column]any{
            "stock": product.Stock - in.Quantity,
        }); err != nil {
            return err
        }

        order, err = s.orders.Insert(ctx, map[dxsql.Column]any{
            "id":             "ord-" + strings.ToLower(rand.Text()[:10]),
            "product_id":     product.ID,
            "customer_id":    in.CustomerID,
            "customer_email": in.CustomerEmail,
            "quantity":       in.Quantity,
            "total_cents":    product.PriceCents * in.Quantity,
            "status":         OrderStatusPlaced,
        })
        return err
    })
    if err != nil {
        return Order{}, err
    }

    s.log.InfoContext(ctx, "order placed",
        slog.String("order_id", order.ID),
        slog.String("product_id", order.ProductID),
        slog.Int("quantity", order.Quantity),
        slog.Int("total_cents", order.TotalCents),
    )
    return order, nil
}

// ListOrdersForCustomer returns only the customer's own orders, newest first.
func (s *Service) ListOrdersForCustomer(ctx context.Context, customerID string) ([]Order, error) {
    return s.orders.
        Where(dxsql.Eq("customer_id", customerID)).
        Order(dxsql.Desc("created_at")).
        Limit(100).
        Find(ctx)
}

// GetOrderForCustomer loads a single order owned by customerID.
func (s *Service) GetOrderForCustomer(ctx context.Context, customerID, orderID string) (Order, error) {
    return s.orders.
        Where(dxsql.Eq("id", orderID), dxsql.Eq("customer_id", customerID)).
        One(ctx)
}
```

## 4. Wire the public catalog routes first

Before we add authentication in Part 4, let's expose the public catalog endpoints (`GET /api/products` and
`GET /api/products/{id}`) in `internal/shop/handler.go`:

```go title="internal/shop/handler.go"
package shop

import (
    "context"

    httpx "github.com/datakaveri/dx-common-go/platform/http"
)

// Handler exposes the shop's HTTP endpoints using platform/http typed handlers.
type Handler struct {
    svc *Service
}

// NewHandler creates an HTTP handler backed by svc.
func NewHandler(svc *Service) *Handler {
    return &Handler{svc: svc}
}

// Routes declares the shop endpoints. We will add protected order and admin
// routes in Part 4 once JWT authentication is turned on.
func (h *Handler) Routes() []httpx.RouteSet {
    return []httpx.RouteSet{
        httpx.Routes("/products",
            httpx.GET("", httpx.Handle(h.listProducts), httpx.Public()),
            httpx.GET("/{id}", httpx.Handle(h.getProduct), httpx.Public()),
        ),
    }
}

func (h *Handler) listProducts(ctx context.Context, _ httpx.None) ([]Product, error) {
    return h.svc.ListProducts(ctx)
}

type byIDRequest struct {
    ID string `path:"id"`
}

func (h *Handler) getProduct(ctx context.Context, in byIDRequest) (Product, error) {
    return h.svc.GetProduct(ctx, in.ID)
}
```

Update `Wire` in `cmd/server/main.go` to construct `Service` and pass `handler.Routes()...` to `httpx.NewRouter`:

```go title="cmd/server/main.go (Wire excerpt)"
Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
    svc := shop.NewService(app.Database(), app.Transactions(), app.Logger)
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
```

## 5. Try the plain JSON API and RFC 9457 errors

Run the server (`go run ./cmd/server`) and call it with `curl`:

```bash
# List seeded products (200 OK — plain JSON array, no wrapper envelope)
curl -s http://localhost:8080/api/products

# Fetch one product (200 OK)
curl -s http://localhost:8080/api/products/prod-keyboard

# Ask for a product that does not exist (404 Not Found — RFC 9457 JSON)
curl -i http://localhost:8080/api/products/does-not-exist
```

Look at the 404 response:

```http
HTTP/1.1 404 Not Found
Content-Type: application/problem+json

{"code":"ERR_NOT_FOUND","detail":"not found","status":404,"title":"Not Found","type":"about:blank"}
```

You wrote **zero** HTTP status-code mapping code. `dxsql.Repo.Get` returned `errors.NotFound`, and `httpx.Handle`
automatically rendered it as a clean RFC 9457 Problem Details document. The same happens for `errors.Validation`
(`400 Bad Request`) and `errors.Conflict` (`409 Conflict` when stock runs out).

Next: we should never let anonymous callers place orders or restock inventory — let's lock those endpoints down in
[Part 4 — JWT Authentication & Integrating Keycloak](04-jwt-and-keycloak.md).
