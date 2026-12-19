---
title: "Plain Shop Tutorial — 4. JWT Authentication & Integrating Keycloak"
sidebar_label: "4. JWT Auth & Keycloak"
description: Protect Plain Shop endpoints with RS256 JWT validation, httpx.Actor, and role gates, first using a lightweight local issuer and then switching to Keycloak via config alone.
---

# JWT Authentication & Integrating Keycloak

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status.
:::

Browsing products should be public, but placing orders and restocking inventory must know **who is calling** and
**what they are allowed to do**:

- **Authentication** answers *"who are you?"* (proving the caller is Alice, `alice@example.com`).
- **Authorization** answers *"what are you allowed to do?"* (only callers with the `admin` role can add products or
  restock inventory; shoppers can only view their own orders).

## 1. JWT, RS256, and JWKS in plain words

Modern APIs usually authenticate callers with a **JWT** (JSON Web Token) — a compact, signed text string sent in the
HTTP `Authorization: Bearer <token>` header.

A JWT contains **claims** (facts about the caller, such as `sub` for user ID, `email`, `iss` for who issued the token,
`aud` for which API the token is meant for, `exp` for when it expires, and `realm_access.roles` for roles).

How does your API know nobody forged a token claiming to be an admin?

- The **identity provider** (such as Keycloak, Auth0, Okta, or a local dev issuer) signs every token with its **private
  key** using the **RS256** (RSA + SHA-256) algorithm.
- The identity provider publishes the matching **public keys** at a standard URL called a **JWKS** (JSON Web Key Set)
  endpoint, such as `/.well-known/jwks.json` or `/realms/shop/protocol/openid-connect/certs`.
- Your API downloads those public keys, caches them, and checks every incoming token's signature, issuer (`iss`),
  audience (`aud`), and expiry (`exp`).

With `dx-common-go`, you do **not** write any of that verification, key-caching, key-rotation, or `401`/`403`
middleware code. `profile.Plain()` ships two built-in **OIDC** (OpenID Connect — the standard identity layer built on
top of OAuth 2.0 and JWTs) drivers:

- `stack.identity: oidc` — works with any OpenID Connect provider (and our lightweight local dev issuer).
- `stack.identity: keycloak` — the exact same verifier under the `keycloak:` config section name.

## 2. Protect the routes with `httpx.Actor` and `httpx.Roles`

Update `internal/shop/handler.go` to add the admin product routes and the customer order routes:

```go title="internal/shop/handler.go"
// Routes declares every product and order endpoint and its authentication rule.
func (h *Handler) Routes() []httpx.RouteSet {
    return []httpx.RouteSet{
        httpx.Routes("/products",
            // Anyone browsing the store can view the catalog.
            httpx.GET("", httpx.Handle(h.listProducts), httpx.Public()),
            httpx.GET("/{id}", httpx.Handle(h.getProduct), httpx.Public()),
            // Only callers whose JWT carries the "admin" role can change inventory.
            httpx.POST("", httpx.Handle(h.createProduct), httpx.Roles("admin")),
            httpx.PATCH("/{id}/stock", httpx.Handle(h.restockProduct), httpx.Roles("admin")),
        ),
        httpx.Routes("/orders",
            // Omitting httpx.Public() enforces a valid JWT automatically.
            httpx.POST("", httpx.Handle(h.placeOrder)),
            httpx.GET("", httpx.Handle(h.listOrders)),
            httpx.GET("/{id}", httpx.Handle(h.getOrder)),
        ),
    }
}
```

Now look at how a protected handler reads the verified caller. Embed **`httpx.Actor`** in the request struct:

```go title="internal/shop/handler.go (protected handlers)"
// placeOrderRequest embeds httpx.Actor so the SDK binds the verified JWT caller
// into in.Actor.ID and in.Actor.Email before the handler runs.
type placeOrderRequest struct {
    httpx.Actor
    ProductID string `json:"productId"`
    Quantity  int    `json:"quantity"`
}

func (h *Handler) placeOrder(ctx context.Context, in placeOrderRequest) (httpx.Created[Order], error) {
    order, err := h.svc.PlaceOrder(ctx, PlaceOrderInput{
        ProductID:     in.ProductID,
        Quantity:      in.Quantity,
        CustomerID:    in.Actor.ID,
        CustomerEmail: in.Actor.Email,
    })
    return httpx.Created[Order]{Value: order}, err
}

type authedRequest struct {
    httpx.Actor
}

func (h *Handler) listOrders(ctx context.Context, in authedRequest) ([]Order, error) {
    return h.svc.ListOrdersForCustomer(ctx, in.Actor.ID)
}

// Use OrderID instead of ID so it never shadows the embedded in.Actor.ID field.
type getOrderRequest struct {
    httpx.Actor
    OrderID string `path:"id"`
}

func (h *Handler) getOrder(ctx context.Context, in getOrderRequest) (Order, error) {
    return h.svc.GetOrderForCustomer(ctx, in.Actor.ID, in.OrderID)
}
```

Notice three huge security wins the SDK gives you automatically:

1. **Secure by default:** Every route without `httpx.Public()` requires a valid JWT. You can never accidentally leave
   an endpoint open just because you forgot a middleware line.
2. **Impossible to spoof:** `in.Actor.ID` and `in.Actor.Email` come from the cryptographically verified JWT — never
   from a field in the JSON request body.
3. **One-line role checks:** `httpx.Roles("admin")` inspects the verified caller's roles and returns `403 Forbidden`
   before your handler ever runs if the caller lacks `"admin"`.

## 3. Start locally with a tiny RS256 / JWKS token issuer

Before spinning up a full Keycloak server, it helps to **see** RS256 signing and JWKS verification in action with zero
heavy containers. The reference project includes a small ~110-line local helper at `cmd/devauth/main.go` that:

1. generates a fresh 2048-bit RSA key pair in memory on start-up;
2. serves the public key at `GET /.well-known/jwks.json`;
3. mints signed RS256 JWTs on `POST /token` with the exact same `realm_access.roles` claim shape Keycloak emits.

Add `stack.identity: oidc` and the `oidc:` block to `config.yaml`:

```yaml title="config.yaml (adding JWT authentication)"
stack:
  identity: oidc

oidc:
  jwks_url: http://localhost:8090/.well-known/jwks.json
  issuer: http://localhost:8090
  audience: shop-api
```

Notice we changed **zero lines** in `cmd/server/main.go`! `httpx.RouterSpec{Base: "/api", App: app}` automatically
picks up the identity driver from `app`.

Start `cmd/devauth` in one terminal and `cmd/server` in another:

```bash
# Terminal 1: start the local RS256/JWKS issuer
go run ./cmd/devauth

# Terminal 2: start Plain Shop
go run ./cmd/server
```

Now test all three auth outcomes:

```bash
# 1. No token -> 401 Unauthorized
curl -i -X POST http://localhost:8080/api/orders \
    -H "Content-Type: application/json" \
    -d '{"productId":"prod-keyboard","quantity":1}'

# 2. Fetch a customer token for Alice
CUSTOMER_JWT=$(curl -s -X POST http://localhost:8090/token \
    -d '{"sub":"user-alice","email":"alice@example.com","roles":["customer"]}' \
    | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')

# 3. Customer tries to restock -> 403 Forbidden (requires "admin" role)
curl -i -X PATCH http://localhost:8080/api/products/prod-keyboard/stock \
    -H "Authorization: Bearer $CUSTOMER_JWT" \
    -H "Content-Type: application/json" \
    -d '{"delta":5}'

# 4. Customer places an order -> 201 Created
curl -i -X POST http://localhost:8080/api/orders \
    -H "Authorization: Bearer $CUSTOMER_JWT" \
    -H "Content-Type: application/json" \
    -d '{"productId":"prod-keyboard","quantity":1}'
```

Look at your server log after step 4: `user_id=user-alice` appears automatically on the request log line, right beside
`request_id`.

## 4. Integrating real Keycloak (zero Go code changes)

Now let's switch from the local dev issuer to real **Keycloak** (an open-source identity and access management server
that manages users, passwords, realms, roles, and OpenID Connect tokens).

### Step A: Add Keycloak to `compose.yaml`

We attach Keycloak to a Docker Compose **profile** (`profiles: ["keycloak"]`) so everyday `docker compose up -d` stays
fast and lightweight, and you can start Keycloak whenever you want it:

```yaml title="compose.yaml (adding optional Keycloak)"
  keycloak:
    image: quay.io/keycloak/keycloak:26.0
    profiles: ["keycloak"]
    command: ["start-dev", "--import-realm", "--http-port=8081"]
    environment:
      KEYCLOAK_ADMIN: admin
      KEYCLOAK_ADMIN_PASSWORD: admin-local-password
    ports:
      - "8081:8081"
    volumes:
      - ./keycloak/realm-shop.json:/opt/keycloak/data/import/realm-shop.json:ro
```

### Step B: Pre-configure the `shop` realm

Keycloak can import a realm JSON file automatically on start-up (`--import-realm`), so you never have to click through
ten admin screens just to create users and roles. The full file lives in `examples/plain-shop-go/keycloak/realm-shop.json`
and sets up:

- **Realm:** `shop`
- **Realm roles:** `customer` and `admin`
- **Client:** `shop-client` with an **audience mapper** (`oidc-audience-mapper`) that puts `"aud": "shop-api"` inside
  every issued access token (important: `dx-common-go` enforces `aud` so a token issued for another service can never
  be replayed against Plain Shop!)
- **Demo users:** `alice` (`customer` role) and `storeadmin` (`admin` + `customer` roles)

### Step C: Switch `config.yaml` to Keycloak

Change five lines in `config.yaml` (or override them with environment variables):

```yaml title="config.yaml (switching to Keycloak)"
stack:
  identity: keycloak

keycloak:
  jwks_url: http://localhost:8081/realms/shop/protocol/openid-connect/certs
  issuer: http://localhost:8081/realms/shop
  audience: shop-api
```

Start Keycloak and boot the exact same server binary:

```bash
docker compose --profile keycloak up -d

STACK_IDENTITY=keycloak \
KEYCLOAK_JWKS_URL=http://localhost:8081/realms/shop/protocol/openid-connect/certs \
KEYCLOAK_ISSUER=http://localhost:8081/realms/shop \
KEYCLOAK_AUDIENCE=shop-api \
go run ./cmd/server
```

**Zero lines of Go code changed.** Because your handlers only see `httpx.Actor` (`identity.Subject`) and the router
delegates verification to the `stack.Identity` driver, moving from a local JWKS server to Keycloak — or from Keycloak
to Auth0 or Entra ID — is purely a configuration change.

Next: our shop can browse products, authenticate users, and take orders safely. Now let's see what breaks when an order
triggers follow-up work, and why we add RabbitMQ in [Part 5 — Why RabbitMQ? Asynchronous Order Events](05-rabbitmq-events.md).
