package shop_test

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/cache"
	dxerrors "github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/events"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/http/middleware"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/security/identity"

	"github.com/datakaveri/plain-shop-go/internal/shop"
)

func newTestCache(t *testing.T) cache.Scope {
	t.Helper()
	mem := cache.NewMemory()
	t.Cleanup(func() { _ = mem.Close() })
	return cache.New(mem, cache.WithPrefix("plain-shop")).Namespace("products").TTL(time.Minute)
}

func TestCreateProductRejectsInvalidInputs(t *testing.T) {
	svc := shop.NewService(nil, nil, newTestCache(t), events.NewMemory(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	cases := []struct {
		name string
		in   shop.CreateProductInput
	}{
		{name: "missing sku", in: shop.CreateProductInput{Name: "Keyboard", PriceCents: 1000, Stock: 5}},
		{name: "missing name", in: shop.CreateProductInput{SKU: "KB-1", PriceCents: 1000, Stock: 5}},
		{name: "zero price", in: shop.CreateProductInput{SKU: "KB-1", Name: "Keyboard", PriceCents: 0, Stock: 5}},
		{name: "negative stock", in: shop.CreateProductInput{SKU: "KB-1", Name: "Keyboard", PriceCents: 1000, Stock: -1}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.CreateProduct(context.Background(), tc.in)
			if err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			if !stderrors.Is(err, dxerrors.ErrValidation) {
				t.Fatalf("expected ErrValidation, got %v", err)
			}
		})
	}
}

func TestPlaceOrderRejectsInvalidInputs(t *testing.T) {
	svc := shop.NewService(nil, nil, newTestCache(t), events.NewMemory(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	cases := []struct {
		name string
		in   shop.PlaceOrderInput
	}{
		{name: "empty productId", in: shop.PlaceOrderInput{ProductID: "", Quantity: 1}},
		{name: "zero quantity", in: shop.PlaceOrderInput{ProductID: "prod-1", Quantity: 0}},
		{name: "negative quantity", in: shop.PlaceOrderInput{ProductID: "prod-1", Quantity: -2}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.PlaceOrder(context.Background(), tc.in)
			if err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			if !stderrors.Is(err, dxerrors.ErrValidation) {
				t.Fatalf("expected ErrValidation, got %v", err)
			}
		})
	}
}

func TestRoutesEnforceAuthAndAdminRole(t *testing.T) {
	svc := shop.NewService(nil, nil, newTestCache(t), events.NewMemory(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := shop.NewHandler(svc)

	// Fake auth middleware that reads test roles from headers so we can verify
	// the router's 401 and 403 gates without spinning up a JWKS server.
	testAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sub := r.Header.Get("X-Test-Sub")
			if sub == "" {
				next.ServeHTTP(w, r)
				return
			}
			var roles []string
			if role := r.Header.Get("X-Test-Role"); role != "" {
				roles = []string{role}
			}
			ctx := identity.With(r.Context(), identity.Subject{
				ID:    sub,
				Email: sub + "@example.com",
				Roles: roles,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}

	plainStyle, err := (style.Config{Format: style.Plain}).Build()
	if err != nil {
		t.Fatalf("build plain style: %v", err)
	}
	router := httpx.NewRouter(
		httpx.RouterSpec{
			Base:  "/api",
			Style: plainStyle,
			Auth:  httpx.AuthSpec{Authenticate: testAuth},
		},
		h.Routes()...,
	)

	t.Run("unauthenticated order returns 401 problem json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/orders", bytes.NewBufferString(`{"productId":"prod-keyboard","quantity":1}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
		}
		var problem map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatalf("expected JSON problem body, got %q: %v", rec.Body.String(), err)
		}
		if problem["status"] != float64(http.StatusUnauthorized) {
			t.Fatalf("expected RFC 9457 status 401, got %v", problem["status"])
		}
	})

	t.Run("customer cannot create product and receives 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/products", bytes.NewBufferString(`{"sku":"NEW-1","name":"Mouse","priceCents":2500,"stock":10}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Sub", "alice")
		req.Header.Set("X-Test-Role", "customer")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("validation errors render as 400 problem json for authenticated caller", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/orders", bytes.NewBufferString(`{"productId":"prod-keyboard","quantity":0}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Sub", "alice")
		req.Header.Set("X-Test-Role", "customer")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("real OIDC middleware 401 renders as RFC 9457 without urn:dx leak", func(t *testing.T) {
		oidcAuth := middleware.Resolve(middleware.AuthConfig{
			JWT: middleware.JWTConfig{
				Enabled:  true,
				JwksURL:  "http://127.0.0.1:1/certs",
				Issuer:   "https://idp.example/realms/shop",
				Audience: "plain-shop",
			},
		})
		oidcRouter := httpx.NewRouter(
			httpx.RouterSpec{
				Base:  "/api",
				Style: plainStyle,
				Auth:  httpx.AuthSpec{Authenticate: oidcAuth},
			},
			h.Routes()...,
		)
		req := httptest.NewRequest(http.MethodPost, "/api/orders", bytes.NewBufferString(`{"productId":"prod-keyboard","quantity":1}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		oidcRouter.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
		}
		var problem map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatalf("expected JSON problem body, got %q: %v", rec.Body.String(), err)
		}
		if problem["type"] != "about:blank" || problem["code"] != "ERR_UNAUTHORIZED" {
			t.Fatalf("expected RFC 9457 about:blank + ERR_UNAUTHORIZED, got %v", problem)
		}
	})
}

func TestOrderPlacedTopicDeliversOnMemoryBus(t *testing.T) {
	bus := events.NewMemory()
	defer func() { _ = bus.Close() }()

	var received shop.OrderPlaced
	if err := shop.OrderPlacedTopic.Subscribe(bus, "test-group", func(_ context.Context, evt shop.OrderPlaced) error {
		received = evt
		return nil
	}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	want := shop.OrderPlaced{
		OrderID:       "ord-123",
		ProductID:     "prod-keyboard",
		ProductName:   "Mechanical Keyboard",
		CustomerID:    "user-alice",
		CustomerEmail: "alice@example.com",
		Quantity:      2,
		TotalCents:    17998,
	}
	if err := shop.OrderPlacedTopic.Publish(context.Background(), bus, want, events.WithID(want.OrderID)); err != nil {
		t.Fatalf("publish: %v", err)
	}

	if received.OrderID != want.OrderID || received.TotalCents != want.TotalCents {
		t.Fatalf("expected %+v, got %+v", want, received)
	}
}

func TestProductCacheGetOrLoadAndInvalidate(t *testing.T) {
	productCache := newTestCache(t)
	ctx := context.Background()

	loads := 0
	loadProduct := func(_ context.Context) (shop.Product, error) {
		loads++
		return shop.Product{ID: "prod-keyboard", Name: "Mechanical Keyboard", Stock: 15 - loads}, nil
	}

	// First read misses the cache and invokes the loader.
	first, err := cache.GetOrLoad(ctx, productCache, "prod-keyboard", loadProduct)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	// Second read hits the cache and skips the loader.
	second, err := cache.GetOrLoad(ctx, productCache, "prod-keyboard", loadProduct)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	if loads != 1 || first.Stock != second.Stock {
		t.Fatalf("expected 1 DB load and cached stock %d, got loads=%d second=%d", first.Stock, loads, second.Stock)
	}

	// After invalidation (as PlaceOrder/Restock do after commit), the next read reloads fresh stock.
	if err := productCache.Delete(ctx, "prod-keyboard"); err != nil {
		t.Fatalf("delete cache key: %v", err)
	}
	reloaded, err := cache.GetOrLoad(ctx, productCache, "prod-keyboard", loadProduct)
	if err != nil {
		t.Fatalf("reloaded: %v", err)
	}
	if loads != 2 || reloaded.Stock != 13 {
		t.Fatalf("expected 2nd load with fresh stock 13, got loads=%d stock=%d", loads, reloaded.Stock)
	}
}
