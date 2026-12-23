package datasets_test

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/audit"
	"github.com/datakaveri/dx-common-go/platform/authz/drift"
	"github.com/datakaveri/dx-common-go/platform/authz/manifest"
	dxerrors "github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/events"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/http/openapi"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
	"github.com/datakaveri/dx-common-go/platform/storage"

	dxdatasets "github.com/datakaveri/dx-datasets-go"
	"github.com/datakaveri/dx-datasets-go/internal/datasets"
)

func TestOpenAPIManifestMatchesRouterWithNoDrift(t *testing.T) {
	compiled, err := manifest.FromOpenAPIData(dxdatasets.OpenAPISpec, manifest.CompileOptions{
		Service:  "dx-datasets-go",
		Revision: "tutorial",
	})
	if err != nil {
		t.Fatalf("compile OpenAPI manifest: %v", err)
	}

	svc := datasets.NewService(nil, nil, storage.NewMemory(), slog.New(slog.DiscardHandler))
	h := datasets.NewHandler(svc)

	// Fails if any route lacks OpID, any OpenAPI operation lacks x-dx-authz,
	// or the route's role/auth posture disagrees with openapi.yaml.
	drift.AssertNoDrift(t, compiled, h.Routes())
}

func TestListSchemaCoversEveryDeclaredFilterKey(t *testing.T) {
	for _, k := range datasets.ListFilterSpec.Keys() {
		if _, ok := datasets.ListSchema.Fields[k]; !ok {
			t.Fatalf("ListSchema is missing mapping for filter key %q", k)
		}
	}
}

func TestCreateRejectsInvalidInputAndMissingOrg(t *testing.T) {
	svc := datasets.NewService(nil, nil, storage.NewMemory(), slog.New(slog.DiscardHandler))

	providerWithOrg := identity.Subject{
		ID:      "33333333-3333-4333-8333-333333333331",
		Org:     "11111111-1111-4111-8111-111111111111",
		OrgName: "City Mobility Board",
		Roles:   []string{"provider"},
	}

	if _, err := svc.Create(context.Background(), providerWithOrg, datasets.CreateInput{
		Title:    "Hi",
		Category: "mobility",
	}); !stderrors.Is(err, dxerrors.ErrValidation) {
		t.Fatalf("expected ErrValidation for short title, got %v", err)
	}

	if _, err := svc.Create(context.Background(), providerWithOrg, datasets.CreateInput{
		Title:    "Valid Dataset Title",
		Category: "unknown",
	}); !stderrors.Is(err, dxerrors.ErrValidation) {
		t.Fatalf("expected ErrValidation for unknown category, got %v", err)
	}

	providerWithoutOrg := identity.Subject{ID: "33333333-3333-4333-8333-333333333331", Roles: []string{"provider"}}
	if _, err := svc.Create(context.Background(), providerWithoutOrg, datasets.CreateInput{
		Title:    "Valid Dataset Title",
		Category: "mobility",
	}); !stderrors.Is(err, dxerrors.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when org is missing, got %v", err)
	}
}

func TestDXRouterEnforcesEnvelopesRolesAndStrictQuery(t *testing.T) {
	doc, err := openapi.Load(dxdatasets.OpenAPISpec)
	if err != nil {
		t.Fatalf("load openapi: %v", err)
	}

	svc := datasets.NewService(nil, nil, storage.NewMemory(), slog.New(slog.DiscardHandler))
	h := datasets.NewHandler(svc)

	testAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sub := r.Header.Get("X-Test-Sub")
			if sub == "" {
				next.ServeHTTP(w, r)
				return
			}
			ctx := identity.With(r.Context(), identity.Subject{
				ID:      sub,
				Org:     r.Header.Get("X-Test-Org"),
				OrgName: "Test Org",
				Roles:   strings.Split(r.Header.Get("X-Test-Roles"), ","),
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}

	bus := events.NewMemory()
	defer func() { _ = bus.Close() }()
	aud := audit.New(bus, audit.Config{Exchange: "auditing", RoutingKey: "user.action"}, nil)

	// Nil Style selects the DX envelope and urn:dx error format automatically.
	router := httpx.NewRouter(
		httpx.RouterSpec{
			Base:       "/dx/v1",
			URNs:       "datasets",
			OpenAPI:    doc.Mount(openapi.Options{SwaggerUI: true, ValidateRequests: true}),
			Auth:       httpx.AuthSpec{Authenticate: testAuth},
			Middleware: []func(http.Handler) http.Handler{audit.Middleware(aud, "dx-datasets-go")},
		},
		h.Routes()...,
	)

	t.Run("unauthenticated caller receives 401 with urn:dx error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/dx/v1/datasets", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error json: %v", err)
		}
		typ, _ := body["type"].(string)
		if !strings.HasPrefix(typ, "urn:dx:") {
			t.Fatalf("expected urn:dx error type, got %q", typ)
		}
	})

	t.Run("consumer cannot create dataset and gets 403 urn:dx:as:Forbidden", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/dx/v1/datasets",
			bytes.NewBufferString(`{"title":"Solar Output","category":"energy"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Sub", "33333333-3333-4333-8333-333333333333")
		req.Header.Set("X-Test-Roles", "consumer")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error json: %v", err)
		}
		if body["type"] != "urn:dx:as:Forbidden" {
			t.Fatalf("expected urn:dx:as:Forbidden, got %v", body["type"])
		}
	})

	t.Run("unknown query parameter is rejected with 400 by ListContract", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/dx/v1/datasets?bogus=1", nil)
		req.Header.Set("X-Test-Sub", "33333333-3333-4333-8333-333333333333")
		req.Header.Set("X-Test-Roles", "consumer")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("OpenAPI query validation accepts repeated and CSV category filters and rejects unknown values", func(t *testing.T) {
		okNext := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		failNext := func(w http.ResponseWriter, _ *http.Request, err error) {
			w.WriteHeader(dxerrors.HTTPStatusOf(err))
		}
		check := doc.Validator(openapi.Options{ValidateRequests: true}, failNext)(okNext)

		for _, q := range []string{
			"/dx/v1/datasets?category=mobility",
			"/dx/v1/datasets?category=mobility&category=weather",
			"/dx/v1/datasets?category=mobility,weather&status=draft,published",
		} {
			rec := httptest.NewRecorder()
			check.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, q, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected OpenAPI validator to accept %s, got %d", q, rec.Code)
			}
		}

		for _, badQ := range []string{
			"/dx/v1/datasets?category=invalid",
			"/dx/v1/datasets?category=mobility,invalid",
			"/dx/v1/datasets?status=archived",
		} {
			rec := httptest.NewRecorder()
			check.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, badQ, nil))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected OpenAPI validator to reject %s with 400, got %d", badQ, rec.Code)
			}
		}
	})

	t.Run("OpenAPI JSON document is served at /docs/openapi.json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/docs/openapi.json", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for /docs/openapi.json, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "DX Dataset Vault API") {
			t.Fatalf("unexpected openapi.json body: %s", rec.Body.String())
		}
	})
}
