package shop

import (
	"context"

	httpx "github.com/datakaveri/dx-common-go/platform/http"
)

// Handler exposes the shop's HTTP endpoints using platform/http typed handlers.
// Notice there are zero references to any router library or manual JSON writers.
type Handler struct {
	svc *Service
}

// NewHandler creates an HTTP handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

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

func (h *Handler) listProducts(ctx context.Context, _ httpx.None) ([]Product, error) {
	return h.svc.ListProducts(ctx)
}

type byIDRequest struct {
	ID string `path:"id"`
}

func (h *Handler) getProduct(ctx context.Context, in byIDRequest) (Product, error) {
	return h.svc.GetProduct(ctx, in.ID)
}

type createProductRequest struct {
	SKU        string `json:"sku"`
	Name       string `json:"name"`
	PriceCents int    `json:"priceCents"`
	Stock      int    `json:"stock"`
}

func (h *Handler) createProduct(ctx context.Context, in createProductRequest) (httpx.Created[Product], error) {
	p, err := h.svc.CreateProduct(ctx, CreateProductInput{
		SKU:        in.SKU,
		Name:       in.Name,
		PriceCents: in.PriceCents,
		Stock:      in.Stock,
	})
	return httpx.Created[Product]{Value: p}, err
}

type restockRequest struct {
	ID    string `path:"id"`
	Delta int    `json:"delta"`
}

func (h *Handler) restockProduct(ctx context.Context, in restockRequest) (Product, error) {
	return h.svc.Restock(ctx, in.ID, in.Delta)
}

// placeOrderRequest embeds httpx.Actor so the SDK binds the verified JWT caller
// into in.ID and in.Email before the handler runs.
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

type getOrderRequest struct {
	httpx.Actor
	OrderID string `path:"id"`
}

func (h *Handler) getOrder(ctx context.Context, in getOrderRequest) (Order, error) {
	return h.svc.GetOrderForCustomer(ctx, in.Actor.ID, in.OrderID)
}
