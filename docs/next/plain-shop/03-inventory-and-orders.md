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

## 3. Build the service layer step by step

Instead of dropping all of `internal/shop/service.go` in one giant block, let's build it **one piece at a time** so
every SDK method and query makes sense as you write it. At the end of this section you will also find a collapsible
copy of the complete file.

### 3.1 Imports, input types, and `NewService`

Start `internal/shop/service.go` with the package header, input structs, `Service` struct, and constructor:

```go title="internal/shop/service.go (part 1 — types & constructor)"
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
```

**What is happening here:**

- **`dxsql.NewRepo[Product](db, dxsql.WithTable[Product]("products"))`** creates a typed **repository** (a helper that
  runs SQL queries for one table and scans rows straight into `Product` structs). At startup it reads the `db:"..."`
  tags on `Product` once so every query selects the exact columns your struct expects — never `SELECT *`.
- **Zero `pgx` imports:** `Service` only accepts SDK interfaces (`dxsql.DB`, `dxsql.Manager`) and Go's standard
  `*slog.Logger`, keeping your business logic decoupled from any database driver.

### 3.2 Reading data: `ListProducts` and `GetProduct`

Next, add the two read methods to `internal/shop/service.go`:

```go title="internal/shop/service.go (part 2 — read queries)"
// ListProducts returns the catalog sorted alphabetically by name.
func (s *Service) ListProducts(ctx context.Context) ([]Product, error) {
    return s.products.All().Order(dxsql.Asc("name")).Limit(100).Find(ctx)
}

// GetProduct returns one product by ID, or a 404 NotFound error when absent.
func (s *Service) GetProduct(ctx context.Context, id string) (Product, error) {
    return s.products.Get(ctx, id)
}
```

**How `s.products.All().Order(dxsql.Asc("name")).Limit(100).Find(ctx)` works:**

Everything *before* `.Find(ctx)` does **no database work at all** — it only builds a lightweight in-memory `*dxsql.Query[Product]`
struct describing *what* you want:

1. **`.All()`** — starts a `SELECT` query with no `WHERE` filter.
2. **`.Order(dxsql.Asc("name"))`** — adds `ORDER BY "name" ASC` (use `dxsql.Desc(...)` for descending).
3. **`.Limit(100)`** — caps the result at 100 rows so an endpoint never dumps an unbounded table into memory.
4. **`.Find(ctx)`** — is the **terminal trigger** that actually generates the SQL, sends it to PostgreSQL, and scans
   the returned rows into `[]Product`:

```sql
SELECT "id", "sku", "name", "price_cents", "stock", "created_at"
FROM "products"
ORDER BY "name" ASC
LIMIT 100
```

**All five terminal triggers on `*dxsql.Query[T]`:** because building a query is separate from executing it, the same
query chain can end with whichever result shape you need:

| Terminal trigger | Return type | What it runs |
|---|---|---|
| `.Find(ctx)` | `([]T, error)` | Runs `SELECT ...` and scans zero, one, or many rows into a slice. |
| `.One(ctx)` | `(T, error)` | Runs `SELECT ...` expecting one row; returns `errors.NotFound` (HTTP `404`) when zero rows match. |
| `.Count(ctx)` | `(int64, error)` | Runs `SELECT COUNT(*) ...` and returns the matching row count. |
| `.Exists(ctx)` | `(bool, error)` | Checks whether at least one matching row exists. |
| `.Paged(ctx, p)` | `(paging.Page[T], error)` | Runs a paginated list query and returns items plus page metadata. |

**Why does `ctx` go into `.Find(ctx)` instead of `.All(ctx)`?** In Go, `context.Context` should never be stored inside
a struct — it is passed only to functions that perform **I/O** (Input/Output, such as talking over the network to
PostgreSQL). `.All()`, `.Order()`, and `.Limit()` do zero I/O; only `.Find(ctx)` talks to the database. Passing `ctx`
right at execution gives `.Find(ctx)` three things automatically:

- **Timeouts and cancellation:** if the HTTP client disconnects or times out, PostgreSQL cancels the query.
- **Automatic transaction joining:** `dxsql` checks `dxsql.TxFrom(ctx)` — if you call `ListProducts(ctx)` inside a
  `tx.Do(ctx, ...)` block, `.Find(ctx)` automatically runs on that transaction; otherwise it uses the pool.
- **Request tracing:** OpenTelemetry attaches the SQL span to the active HTTP request's trace in `ctx`.

And **`s.products.Get(ctx, id)`** is simply shorthand for `s.products.Where(dxsql.Eq("id", id)).One(ctx)` — if no row
matches `id`, it returns `errors.NotFound`, which `httpx.Handle` automatically turns into HTTP `404 Not Found`.

### 3.3 Inserting data: `CreateProduct`

Add `CreateProduct` to validate input and insert a new row:

```go title="internal/shop/service.go (part 3 — insert)"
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
```

**What is happening here:**

- **`errors.Validation(...)`** returns an SDK validation error that `httpx.Handle` translates into HTTP `400 Bad Request`
  automatically — your service never imports `net/http` or hardcodes HTTP status codes.
- **`map[dxsql.Column]any`** uses `dxsql.Column` (a distinct Go type, not a plain `string`) for column names so
  user-supplied strings cannot accidentally reach SQL identifier positions. All values are sent as parameterized query
  arguments (`$1`, `$2`, ...), never interpolated into SQL text.
- **`s.products.Insert(...)`** runs `INSERT INTO "products" (...) VALUES (...) RETURNING ...` and scans the stored row
  back into `Product`, so database-generated defaults like `created_at` are populated immediately without a second
  `SELECT`. If `sku` violates the `UNIQUE` constraint, `dxsql` maps PostgreSQL error `23505` to `errors.Conflict`
  (HTTP `409`).

### 3.4 Atomic updates with row locks: `Restock` and `PlaceOrder`

Now add the two transactional write methods — both update `products.stock`, so both lock the product row inside a
transaction:

```go title="internal/shop/service.go (part 4 — transactional restock & order)"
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
```

**What is happening here:**

- **`s.tx.Do(ctx, func(ctx context.Context) error { ... })`** starts a PostgreSQL transaction, stores it on the inner
  `ctx`, and runs your callback. Notice the callback parameter intentionally shadows `ctx` — every `s.products.*` and
  `s.orders.*` call using that inner `ctx` runs inside the **same** transaction. Returning `nil` commits; returning any
  error (or panicking) rolls back all statements automatically.
- **`.ForUpdate(false)`** appends `FOR UPDATE` to the `SELECT` query, locking that product row until commit. Passing
  `false` means *"do not skip locked rows — wait for the other transaction to finish"* (passing `true` appends
  `FOR UPDATE SKIP LOCKED`, which is useful for background job queues where workers should grab the next unlocked item
  instead of waiting).
- **`errors.Conflict(...)`** rolls back the transaction and tells `httpx.Handle` to respond with HTTP `409 Conflict`
  when `product.Stock < in.Quantity`.
- **`s.log.InfoContext(ctx, ...)`** logs **after** `s.tx.Do` succeeds (never before commit, so a rolled-back order is
  never logged as placed) and automatically carries `request_id` and `trace_id` from `ctx`.

### 3.5 Filtering orders by owner: `ListOrdersForCustomer` and `GetOrderForCustomer`

Finally, add the two customer order queries:

```go title="internal/shop/service.go (part 5 — filtered order reads)"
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

**What is happening here:**

- **`Where(pred1, pred2)`** combines multiple predicates with `AND` (`WHERE "id" = $1 AND "customer_id" = $2`).
- Scoping every order read by `customer_id` ensures a shopper can never read another customer's order by guessing an
  order ID — PostgreSQL returns zero rows, `.One(ctx)` returns `errors.NotFound`, and the API responds with `404`
  (without even revealing whether that order ID belongs to someone else).

<details>
<summary>Complete <code>internal/shop/service.go</code> (all 5 parts combined)</summary>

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

</details>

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

**What each `httpx` piece does:**

- **`httpx.Routes("/products", ...)`** groups routes under `/products`; combined with `Base: "/api"` in `main.go`,
  these become `GET /api/products` and `GET /api/products/{id}`.
- **`httpx.Handle(fn)`** wraps a typed Go function `func(ctx, Req) (Res, error)` into a standard `http.Handler`,
  automatically decoding inputs, marshaling `Res` as JSON (`200 OK`), and turning returned SDK errors into RFC 9457
  JSON errors.
- **`httpx.Public()`** marks a route as accessible without a login token (even once JWT auth is turned on in Part 4).
- **`httpx.None`** tells `httpx.Handle` that `listProducts` takes no request body or path parameters, while
  ``ID string `path:"id"` `` automatically extracts `{id}` from the URL path into `in.ID`.

Next, import your new `internal/shop` package in `cmd/server/main.go` and wire it inside `Wire`.

Here **`shop` is not a variable** — it is the **Go package name** declared by `package shop` at the top of
`internal/shop/models.go`, `service.go`, and `handler.go`. In Go, you import a local package using
`<module-path-from-go.mod>/<folder-path>`, so if your `go.mod` starts with `module github.com/datakaveri/plain-shop-go`,
add `"github.com/datakaveri/plain-shop-go/internal/shop"` to the `import` block in `cmd/server/main.go` (if you used a
different module name in `go mod init`, substitute your own module path):

```go title="cmd/server/main.go (import + Wire excerpt)"
import (
    "context"
    "net/http"

    "github.com/datakaveri/dx-common-go/platform/bootstrap"
    "github.com/datakaveri/dx-common-go/platform/config"
    httpx "github.com/datakaveri/dx-common-go/platform/http"
    "github.com/datakaveri/dx-common-go/platform/observability/metrics"
    "github.com/datakaveri/dx-common-go/platform/profile"

    plainshop "github.com/datakaveri/plain-shop-go"
    "github.com/datakaveri/plain-shop-go/internal/shop" // provides the `shop` package
)

// ...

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
