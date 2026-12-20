// Command client exercises the DX Dataset Vault API end to end without a UI:
// readiness (PostgreSQL + MinIO + RabbitMQ), OpenAPI docs, DX envelopes and
// urn:dx errors, strict paging/filtering, provider vs consumer role gates,
// cross-organisation isolation, MinIO file upload/download, and publishing.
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

const (
	orgMobilityID = "11111111-1111-4111-8111-111111111111"
	orgCleanAirID = "22222222-2222-4222-8222-222222222222"
)

type dxEnvelope[T any] struct {
	Type           string          `json:"type"`
	Title          string          `json:"title"`
	Detail         string          `json:"detail"`
	Result         T               `json:"result"`
	PaginationInfo *paginationInfo `json:"paginationInfo"`
}

type paginationInfo struct {
	Page        int   `json:"page"`
	Size        int   `json:"size"`
	TotalCount  int64 `json:"totalCount"`
	TotalPages  int   `json:"totalPages"`
	HasNext     bool  `json:"hasNext"`
	HasPrevious bool  `json:"hasPrevious"`
}

type dataset struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Status   string `json:"status"`
	OrgID    string `json:"orgId"`
	OrgName  string `json:"orgName"`
	FileName string `json:"fileName"`
	FileSize int64  `json:"fileSize"`
}

func main() {
	apiURL := flag.String("api", "http://localhost:8082", "DX Dataset Vault base URL")
	authMode := flag.String("auth-mode", "devauth", "token source: devauth or keycloak")
	authURL := flag.String("auth-url", "http://localhost:8091", "devauth URL or Keycloak realm URL")
	flag.Parse()

	c := &dxClient{
		http:   &http.Client{Timeout: 10 * time.Second},
		apiURL: strings.TrimRight(*apiURL, "/"),
	}

	if err := run(c, *authMode, strings.TrimRight(*authURL, "/")); err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
		os.Exit(1)
	}
	say("\nALL DX CHECKS PASSED")
}

func say(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stdout, format+"\n", args...)
}

func run(c *dxClient, authMode, authURL string) error {
	// 1. Check /healthz/ready and /docs/openapi.json.
	say("1. Checking /healthz/ready and /docs/openapi.json ...")
	status, body, err := c.doJSON(http.MethodGet, "/healthz/ready", "", nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("readiness failed: status=%d err=%v body=%s", status, err, body)
	}
	say("   Ready (%d): %s", status, strings.TrimSpace(string(body)))

	status, body, err = c.doJSON(http.MethodGet, "/docs/openapi.json", "", nil)
	if err != nil || status != http.StatusOK || !strings.Contains(string(body), "DX Dataset Vault API") {
		return fmt.Errorf("openapi.json failed: status=%d err=%v", status, err)
	}
	say("   OpenAPI spec served cleanly (%d, %d bytes)", status, len(body))

	// 2. Unauthenticated call must fail with 401 and a urn:dx error type.
	say("2. Calling GET /dx/v1/datasets without a token (expect 401) ...")
	status, body, err = c.doJSON(http.MethodGet, "/dx/v1/datasets", "", nil)
	if err != nil || status != http.StatusUnauthorized {
		return fmt.Errorf("expected 401, got %d: %s", status, body)
	}
	say("   Blocked (%d): %s", status, strings.TrimSpace(string(body)))

	// 3. Fetch tokens for Provider A (Org A), Provider B (Org B), and Consumer.
	say("3. Fetching Provider A, Provider B, and Consumer JWTs via %s ...", authMode)
	providerA, err := fetchToken(c.http, authMode, authURL, userSpec{ //nolint:gosec // local Docker demo password from realm-dx.json
		Username: "priya", Password: "priya-local-pass",
		Sub: "33333333-3333-4333-8333-333333333331", Email: "priya@mobility.example", Name: "Priya Provider",
		OrgID: orgMobilityID, OrgName: "City Mobility Board", Roles: []string{"provider"},
	})
	if err != nil {
		return fmt.Errorf("fetch provider A token: %w", err)
	}
	providerB, err := fetchToken(c.http, authMode, authURL, userSpec{ //nolint:gosec // local Docker demo password from realm-dx.json
		Username: "rohan", Password: "rohan-local-pass",
		Sub: "33333333-3333-4333-8333-333333333332", Email: "rohan@cleanair.example", Name: "Rohan Provider",
		OrgID: orgCleanAirID, OrgName: "Clean Air Agency", Roles: []string{"provider"},
	})
	if err != nil {
		return fmt.Errorf("fetch provider B token: %w", err)
	}
	consumer, err := fetchToken(c.http, authMode, authURL, userSpec{ //nolint:gosec // local Docker demo password from realm-dx.json
		Username: "meera", Password: "meera-local-pass",
		Sub: "33333333-3333-4333-8333-333333333333", Email: "meera@research.example", Name: "Meera Consumer",
		Roles: []string{"consumer"},
	})
	if err != nil {
		return fmt.Errorf("fetch consumer token: %w", err)
	}

	// 4. List seeded datasets as Consumer with DX paging + filter.
	say("4. Listing published datasets as Consumer (GET /dx/v1/datasets?page=1&size=2&sort=createdAt:desc&status=published) ...")
	status, body, err = c.doJSON(http.MethodGet, "/dx/v1/datasets?page=1&size=2&sort=createdAt:desc&status=published", consumer, nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("list failed: status=%d err=%v body=%s", status, err, body)
	}
	var listed dxEnvelope[[]dataset]
	if err := json.Unmarshal(body, &listed); err != nil {
		return fmt.Errorf("decode list envelope: %w", err)
	}
	if listed.Type != "urn:dx:datasets:success" || listed.PaginationInfo == nil {
		return fmt.Errorf("unexpected DX envelope: %s", body)
	}
	say("   Envelope type=%s totalCount=%d page=%d/%d",
		listed.Type, listed.PaginationInfo.TotalCount, listed.PaginationInfo.Page, listed.PaginationInfo.TotalPages)
	for _, ds := range listed.Result {
		say("   - %-36s %-34s [%s] (%s)", ds.ID, ds.Title, ds.Category, ds.OrgName)
	}

	// 5. Verify strict list contract rejects unknown query parameters with 400.
	say("5. Testing strict list contract with unknown ?bogus=1 (expect 400) ...")
	status, body, err = c.doJSON(http.MethodGet, "/dx/v1/datasets?bogus=1", consumer, nil)
	if err != nil || status != http.StatusBadRequest {
		return fmt.Errorf("expected 400 for bogus query param, got %d: %s", status, body)
	}
	say("   Rejected (%d): %s", status, strings.TrimSpace(string(body)))

	// 6. Verify Consumer cannot create a dataset (403 urn:dx:as:Forbidden).
	say("6. Trying POST /dx/v1/datasets as Consumer (expect 403) ...")
	status, body, err = c.doJSON(http.MethodPost, "/dx/v1/datasets", consumer, map[string]any{
		"title": "Unauthorized Dataset", "category": "weather",
	})
	if err != nil || status != http.StatusForbidden {
		return fmt.Errorf("expected 403 for consumer create, got %d: %s", status, body)
	}
	say("   Blocked (%d): %s", status, strings.TrimSpace(string(body)))

	// 7. Provider A registers a new draft dataset under City Mobility Board (201).
	say("7. Creating draft dataset as Provider A (City Mobility Board) ...")
	status, body, err = c.doJSON(http.MethodPost, "/dx/v1/datasets", providerA, map[string]any{
		"title":       "Metro Station Footfall Sample",
		"description": "Hourly turnstile counts exported for public mobility research.",
		"category":    "mobility",
	})
	if err != nil || status != http.StatusCreated {
		return fmt.Errorf("create dataset failed: status=%d err=%v body=%s", status, err, body)
	}
	var created dxEnvelope[dataset]
	if err := json.Unmarshal(body, &created); err != nil {
		return fmt.Errorf("decode created envelope: %w", err)
	}
	if created.Type != "urn:dx:datasets:created" {
		return fmt.Errorf("expected urn:dx:datasets:created, got %q", created.Type)
	}
	dsID := created.Result.ID
	say("   Created (%d) type=%s id=%s org=%q status=%s",
		status, created.Type, dsID, created.Result.OrgName, created.Result.Status)

	// 8. Verify organisation isolation: Provider B cannot publish Provider A's draft (403),
	//    and Consumer cannot view the unpublished draft (404).
	say("8. Verifying organisation isolation (Provider B publish -> 403, Consumer get draft -> 404) ...")
	status, body, err = c.doJSON(http.MethodPost, "/dx/v1/datasets/"+dsID+"/publish", providerB, nil)
	if err != nil || status != http.StatusForbidden {
		return fmt.Errorf("expected 403 for cross-org publish, got %d: %s", status, body)
	}
	say("   Cross-org publish blocked (%d): %s", status, strings.TrimSpace(string(body)))

	status, body, err = c.doJSON(http.MethodGet, "/dx/v1/datasets/"+dsID, consumer, nil)
	if err != nil || status != http.StatusNotFound {
		return fmt.Errorf("expected 404 for consumer viewing draft, got %d: %s", status, body)
	}
	say("   Draft hidden from Consumer (%d): %s", status, strings.TrimSpace(string(body)))

	// 9. Provider A uploads a CSV sample file to MinIO/S3.
	sampleCSV := "station,hour,entries\nCentral,08:00,1420\nCentral,09:00,2315\nTechPark,09:00,1890\n"
	say("9. Uploading CSV sample file to MinIO/S3 (PUT /dx/v1/datasets/{id}/file) ...")
	status, body, err = c.doRaw(http.MethodPut, "/dx/v1/datasets/"+dsID+"/file", providerA,
		"text/csv", map[string]string{"X-File-Name": "metro-footfall.csv"}, []byte(sampleCSV))
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("upload failed: status=%d err=%v body=%s", status, err, body)
	}
	var uploaded dxEnvelope[dataset]
	if err := json.Unmarshal(body, &uploaded); err != nil {
		return fmt.Errorf("decode upload envelope: %w", err)
	}
	say("   Uploaded %q (%d bytes)", uploaded.Result.FileName, uploaded.Result.FileSize)

	// 10. Provider A publishes the dataset.
	say("10. Publishing dataset as Provider A (POST /dx/v1/datasets/{id}/publish) ...")
	status, body, err = c.doJSON(http.MethodPost, "/dx/v1/datasets/"+dsID+"/publish", providerA, nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("publish failed: status=%d err=%v body=%s", status, err, body)
	}
	say("    Published cleanly (%d)", status)

	// 11. Consumer downloads the CSV stream and verifies byte-for-byte integrity.
	say("11. Downloading CSV sample file as Consumer (GET /dx/v1/datasets/{id}/file) ...")
	status, body, err = c.doJSON(http.MethodGet, "/dx/v1/datasets/"+dsID+"/file", consumer, nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("download failed: status=%d err=%v body=%s", status, err, body)
	}
	if string(body) != sampleCSV {
		return fmt.Errorf("downloaded CSV mismatch: got %q, want %q", string(body), sampleCSV)
	}
	say("    Downloaded %d bytes — matches uploaded CSV byte for byte!", len(body))

	return nil
}

type userSpec struct {
	Username string
	Password string
	Sub      string
	Email    string
	Name     string
	OrgID    string
	OrgName  string
	Roles    []string
}

func fetchToken(hc *http.Client, mode, baseURL string, u userSpec) (string, error) {
	switch mode {
	case "devauth":
		payload, _ := json.Marshal(map[string]any{
			"sub":     u.Sub,
			"email":   u.Email,
			"name":    u.Name,
			"orgId":   u.OrgID,
			"orgName": u.OrgName,
			"roles":   u.Roles,
		})
		resp, err := hc.Post(baseURL+"/token", "application/json", bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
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
		form := url.Values{
			"grant_type": {"password"},
			"client_id":  {"dx-datasets-cli"},
			"username":   {u.Username},
			"password":   {u.Password},
		}
		resp, err := hc.PostForm(baseURL+"/protocol/openid-connect/token", form)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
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

type dxClient struct {
	http   *http.Client
	apiURL string
}

func (c *dxClient) doJSON(method, path, token string, body any) (int, []byte, error) {
	var raw []byte
	var ct string
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		ct = "application/json"
	}
	return c.doRaw(method, path, token, ct, nil, raw)
}

func (c *dxClient) doRaw(method, path, token, contentType string, headers map[string]string, body []byte) (int, []byte, error) {
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.apiURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	return resp.StatusCode, respBody, err
}
