package shop

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"strings"

	"github.com/datakaveri/dx-common-go/platform/cache"
	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/events"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// CreateProductInput carries the fields needed to add a new catalog item.
type CreateProductInput struct {
	SKU        string
	Name       string
	PriceCents int
	Stock      int
}

// PlaceOrderInput carries the validated order details together with the
// verified customer identity extracted from the caller's JWT.
type PlaceOrderInput struct {
	ProductID     string
	Quantity      int
	CustomerID    string
	CustomerEmail string
}

// Service owns the shop's business rules. It depends only on SDK interfaces
// (dxsql.DB, dxsql.Manager, cache.Scope, events.Bus, *slog.Logger) — never on
// pgx, go-redis, or amqp directly.
type Service struct {
	products     *dxsql.Repo[Product]
	orders       *dxsql.Repo[Order]
	tx           dxsql.Manager
	productCache cache.Scope
	bus          events.Bus
	log          *slog.Logger
}

// NewService constructs a Service wired to the platform database, transaction
// manager, product cache scope, event bus, and logger.
func NewService(db dxsql.DB, tx dxsql.Manager, productCache cache.Scope, bus events.Bus, log *slog.Logger) *Service {
	return &Service{
		products:     dxsql.NewRepo[Product](db, dxsql.WithTable[Product]("products")),
		orders:       dxsql.NewRepo[Order](db, dxsql.WithTable[Order]("orders")),
		tx:           tx,
		productCache: productCache,
		bus:          bus,
		log:          log,
	}
}

// ListProducts returns the catalog sorted alphabetically by name.
func (s *Service) ListProducts(ctx context.Context) ([]Product, error) {
	return s.products.All().Order(dxsql.Asc("name")).Limit(100).Find(ctx)
}

// GetProduct returns one product by ID using cache-aside (Redis in production,
// in-memory in tests). Concurrent misses for the same product collapse into a
// single PostgreSQL query via singleflight inside cache.GetOrLoad.
func (s *Service) GetProduct(ctx context.Context, id string) (Product, error) {
	return cache.GetOrLoad(ctx, s.productCache, id, func(ctx context.Context) (Product, error) {
		return s.products.Get(ctx, id)
	})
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
// concurrent restocks and orders cannot overwrite each other's counts, then
// invalidates the cached product after commit.
func (s *Service) Restock(ctx context.Context, productID string, delta int) (Product, error) {
	if delta <= 0 {
		return Product{}, errors.Validation("delta must be positive")
	}

	var updated Product
	err := s.tx.Do(ctx, func(ctx context.Context) error {
		// Row lock (FOR UPDATE) serialises concurrent updates to the same SKU.
		p, err := s.products.Where(dxsql.Eq("id", productID)).ForUpdate(false).One(ctx)
		if err != nil {
			return err
		}
		updated, err = s.products.UpdateByID(ctx, p.ID, map[dxsql.Column]any{
			"stock": p.Stock + delta,
		})
		if err != nil {
			return err
		}
		// Invalidate only AFTER commit so a concurrent reader cannot repopulate
		// Redis with the old stock value before the transaction finishes.
		return dxsql.AfterCommit(ctx, func(ctx context.Context) error {
			s.invalidateProductCache(ctx, updated.ID)
			return nil
		})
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

// PlaceOrder reserves inventory and creates an order atomically, then
// invalidates the product cache and publishes an OrderPlaced event after the
// database transaction commits.
func (s *Service) PlaceOrder(ctx context.Context, in PlaceOrderInput) (Order, error) {
	if strings.TrimSpace(in.ProductID) == "" {
		return Order{}, errors.Validation("productId is required")
	}
	if in.Quantity <= 0 {
		return Order{}, errors.Validation("quantity must be at least 1")
	}

	var order Order
	var productName string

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
		if err != nil {
			return err
		}
		productName = product.Name

		// Defer cache invalidation and event publishing until AFTER Postgres
		// commits. Running either inside the transaction risks stale cache
		// entries or ghost events if the transaction rolls back.
		return dxsql.AfterCommit(ctx, func(ctx context.Context) error {
			s.invalidateProductCache(ctx, product.ID)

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
				// The order is already durable in Postgres; log the publish error
				// so operators can inspect it rather than telling the buyer their
				// committed order failed.
				s.log.ErrorContext(ctx, "failed to publish order.placed event",
					slog.String("order_id", order.ID),
					dxlog.Err(pubErr),
				)
			}
			return nil
		})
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

// invalidateProductCache drops one product's cached entry on best effort. A
// cache delete failure is logged rather than failing an already-committed write
// because the entry's short TTL still bounds staleness.
func (s *Service) invalidateProductCache(ctx context.Context, productID string) {
	if s.productCache == nil {
		return
	}
	if err := s.productCache.Delete(ctx, productID); err != nil {
		s.log.WarnContext(ctx, "failed to invalidate product cache",
			slog.String("product_id", productID),
			dxlog.Err(err),
		)
	}
}

// ListOrdersForCustomer returns only the signed-in customer's own orders,
// newest first.
func (s *Service) ListOrdersForCustomer(ctx context.Context, customerID string) ([]Order, error) {
	return s.orders.
		Where(dxsql.Eq("customer_id", customerID)).
		Order(dxsql.Desc("created_at")).
		Limit(100).
		Find(ctx)
}

// GetOrderForCustomer loads a single order owned by customerID. Filtering by
// both id and customer_id prevents one shopper from probing another's order IDs.
func (s *Service) GetOrderForCustomer(ctx context.Context, customerID, orderID string) (Order, error) {
	return s.orders.
		Where(dxsql.Eq("id", orderID), dxsql.Eq("customer_id", customerID)).
		One(ctx)
}

// HandleOrderPlaced runs asynchronously whenever an order.placed event arrives
// from the event bus (RabbitMQ in production, or in-memory during tests).
//
// In a larger system this worker sends the confirmation email and notifies the
// warehouse; here it logs the fulfillment record and moves the order status
// from "placed" to "confirmed". Filtering on status = "placed" makes duplicate
// broker deliveries harmless (idempotent).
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
