// Package shop implements the product catalog, inventory transactions, order
// placement, and asynchronous fulfillment flow for the Plain Shop tutorial.
package shop

import (
	"time"

	"github.com/datakaveri/dx-common-go/platform/events"
)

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
