-- Core e-commerce tables: products (inventory) and customer orders.
CREATE TABLE IF NOT EXISTS products (
    id          TEXT PRIMARY KEY,
    sku         TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    price_cents INTEGER NOT NULL CHECK (price_cents > 0),
    stock       INTEGER NOT NULL CHECK (stock >= 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS orders (
    id             TEXT PRIMARY KEY,
    product_id     TEXT NOT NULL REFERENCES products(id),
    customer_id    TEXT NOT NULL,
    customer_email TEXT NOT NULL,
    quantity       INTEGER NOT NULL CHECK (quantity > 0),
    total_cents    INTEGER NOT NULL CHECK (total_cents > 0),
    status         TEXT NOT NULL CHECK (status IN ('placed', 'confirmed')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_orders_customer_created
    ON orders (customer_id, created_at DESC);
