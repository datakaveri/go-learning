// Command client exercises the running Plain Shop API from end to end without
// needing a browser UI: health probe, public catalog, JWT enforcement (401),
// role enforcement (403), atomic order placement (201), and asynchronous
// RabbitMQ confirmation ("placed" -> "confirmed").
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type product struct {
	ID         string `json:"id"`
	SKU        string `json:"sku"`
	Name       string `json:"name"`
	PriceCents int    `json:"priceCents"`
	Stock      int    `json:"stock"`
}

type order struct {
	ID            string `json:"id"`
	ProductID     string `json:"productId"`
	CustomerID    string `json:"customerId"`
	CustomerEmail string `json:"customerEmail"`
	Quantity      int    `json:"quantity"`
	TotalCents    int    `json:"totalCents"`
	Status        string `json:"status"`
}

func main() {
	apiURL := flag.String("api", "http://localhost:8080", "Plain Shop base URL")
	authMode := flag.String("auth-mode", "devauth", "token source: devauth or keycloak")
	authURL := flag.String("auth-url", "http://localhost:8090", "devauth URL or Keycloak realm URL")
	productID := flag.String("product", "prod-keyboard", "product ID to order")
	quantity := flag.Int("qty", 2, "quantity to order")
	flag.Parse()

	c := &shopClient{
		http:   &http.Client{Timeout: 10 * time.Second},
		apiURL: strings.TrimRight(*apiURL, "/"),
	}

	if err := run(c, *authMode, strings.TrimRight(*authURL, "/"), *productID, *quantity); err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("\nALL CHECKS PASSED")
}

func run(c *shopClient, authMode, authURL, productID string, quantity int) error {
	// 1. Check readiness probe (verifies PostgreSQL, RabbitMQ, and Redis are healthy).
	fmt.Println("1. Checking /healthz/ready ...")
	status, body, err := c.do(http.MethodGet, "/healthz/ready", "", nil)
	if err != nil {
		return fmt.Errorf("readiness request failed: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("expected 200 from /healthz/ready, got %d: %s", status, body)
	}
	fmt.Printf("   OK (%d): %s\n", status, strings.TrimSpace(string(body)))

	// 2. Browse seeded products (public endpoint — no token required).
	fmt.Println("2. Listing seeded products (GET /api/products) ...")
	status, body, err = c.do(http.MethodGet, "/api/products", "", nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("list products failed: status=%d err=%v body=%s", status, err, body)
	}
	var products []product
	if err := json.Unmarshal(body, &products); err != nil {
		return fmt.Errorf("decode products: %w", err)
	}
	var beforeStock int
	found := false
	for _, p := range products {
		fmt.Printf("   - %-14s %-22s $%.2f (stock: %d)\n", p.ID, p.Name, float64(p.PriceCents)/100, p.Stock)
		if p.ID == productID {
			beforeStock = p.Stock
			found = true
		}
	}
	if !found {
		return fmt.Errorf("product %q not found in catalog", productID)
	}

	// Warm the Redis product cache with two GET /api/products/{id} reads so step 8
	// proves PlaceOrder invalidates the cache after commit instead of serving stale stock.
	fmt.Printf("   Warming product cache (GET /api/products/%s x2) ...\n", productID)
	for range 2 {
		status, body, err = c.do(http.MethodGet, "/api/products/"+productID, "", nil)
		if err != nil || status != http.StatusOK {
			return fmt.Errorf("warm cache get product failed: status=%d err=%v body=%s", status, err, body)
		}
	}

	// 3. Verify unauthenticated order placement is rejected with 401.
	fmt.Println("3. Trying to place an order without a JWT (expect 401) ...")
	status, body, err = c.do(http.MethodPost, "/api/orders", "", map[string]any{
		"productId": productID,
		"quantity":  quantity,
	})
	if err != nil {
		return err
	}
	if status != http.StatusUnauthorized {
		return fmt.Errorf("expected 401 without JWT, got %d: %s", status, body)
	}
	fmt.Printf("   Blocked as expected (%d): %s\n", status, strings.TrimSpace(string(body)))

	// 4. Obtain customer and admin JWTs.
	fmt.Printf("4. Fetching customer and admin JWTs via %s ...\n", authMode)
	customerToken, err := fetchToken(c.http, authMode, authURL, "alice", "alice-local-pass", []string{"customer"})
	if err != nil {
		return fmt.Errorf("fetch customer token: %w", err)
	}
	adminToken, err := fetchToken(c.http, authMode, authURL, "storeadmin", "admin-local-pass", []string{"admin", "customer"})
	if err != nil {
		return fmt.Errorf("fetch admin token: %w", err)
	}

	// 5. Verify role enforcement: a customer cannot restock inventory (403).
	fmt.Println("5. Trying admin restock with a customer JWT (expect 403) ...")
	status, body, err = c.do(http.MethodPatch, "/api/products/"+productID+"/stock", customerToken, map[string]any{"delta": 5})
	if err != nil {
		return err
	}
	if status != http.StatusForbidden {
		return fmt.Errorf("expected 403 for customer restock, got %d: %s", status, body)
	}
	fmt.Printf("   Blocked as expected (%d): %s\n", status, strings.TrimSpace(string(body)))

	// 6. Place an order as Alice (201 Created).
	fmt.Printf("6. Placing order as Alice for %d x %s (POST /api/orders) ...\n", quantity, productID)
	status, body, err = c.do(http.MethodPost, "/api/orders", customerToken, map[string]any{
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
	fmt.Println("7. Waiting for RabbitMQ fulfillment consumer to confirm the order ...")
	confirmed, err := waitForConfirmation(c, customerToken, created.ID, 5*time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("   Order %s is now %q!\n", confirmed.ID, confirmed.Status)

	// 8. Verify inventory decremented in PostgreSQL AND Redis cache was invalidated.
	fmt.Println("8. Checking updated product stock (verifies Redis cache invalidation) ...")
	status, body, err = c.do(http.MethodGet, "/api/products/"+productID, "", nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("get product failed: status=%d err=%v", status, err)
	}
	var after product
	if err := json.Unmarshal(body, &after); err != nil {
		return err
	}
	if after.Stock != beforeStock-quantity {
		return fmt.Errorf("expected stock %d, got %d", beforeStock-quantity, after.Stock)
	}
	fmt.Printf("   Stock decreased cleanly: %d -> %d\n", beforeStock, after.Stock)

	// 9. Restock using the admin JWT so the catalog stays topped up.
	fmt.Printf("9. Restocking +%d units using admin JWT (PATCH /api/products/%s/stock) ...\n", quantity, productID)
	status, body, err = c.do(http.MethodPatch, "/api/products/"+productID+"/stock", adminToken, map[string]any{"delta": quantity})
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("admin restock failed: status=%d err=%v body=%s", status, err, body)
	}
	var restocked product
	if err := json.Unmarshal(body, &restocked); err != nil {
		return err
	}
	fmt.Printf("   Restocked cleanly: %d -> %d\n", after.Stock, restocked.Stock)

	return nil
}

func waitForConfirmation(c *shopClient, token, orderID string, timeout time.Duration) (order, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, body, err := c.do(http.MethodGet, "/api/orders/"+orderID, token, nil)
		if err != nil || status != http.StatusOK {
			return order{}, fmt.Errorf("get order failed: status=%d err=%v body=%s", status, err, body)
		}
		var o order
		if err := json.Unmarshal(body, &o); err != nil {
			return order{}, err
		}
		if o.Status == "confirmed" {
			return o, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return order{}, fmt.Errorf("timed out waiting for order %s to be confirmed", orderID)
}

func fetchToken(hc *http.Client, mode, baseURL, username, password string, roles []string) (string, error) {
	switch mode {
	case "devauth":
		payload, _ := json.Marshal(map[string]any{
			"sub":   "user-" + username,
			"email": username + "@example.com",
			"name":  username,
			"roles": roles,
		})
		resp, err := hc.Post(baseURL+"/token", "application/json", bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			return "", fmt.Errorf("devauth returned %d: %s", resp.StatusCode, b)
		}
		var out struct {
			AccessToken string `json:"access_token"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return "", err
		}
		return out.AccessToken, nil

	case "keycloak":
		// Standard OAuth 2.0 password grant against Keycloak's realm token endpoint.
		form := url.Values{
			"grant_type": {"password"},
			"client_id":  {"shop-client"},
			"username":   {username},
			"password":   {password},
		}
		resp, err := hc.PostForm(baseURL+"/protocol/openid-connect/token", form)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			return "", fmt.Errorf("keycloak returned %d: %s", resp.StatusCode, b)
		}
		var out struct {
			AccessToken string `json:"access_token"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return "", err
		}
		return out.AccessToken, nil

	default:
		return "", fmt.Errorf("unknown auth-mode %q (use devauth or keycloak)", mode)
	}
}

type shopClient struct {
	http   *http.Client
	apiURL string
}

func (c *shopClient) do(method, path, token string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.apiURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	return resp.StatusCode, respBody, err
}
