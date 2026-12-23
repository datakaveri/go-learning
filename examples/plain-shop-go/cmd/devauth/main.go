// Command devauth is a tiny local OpenID Connect (RS256 + JWKS) token issuer
// for learning and local development.
//
// It exists so you can test real RS256 signature validation, issuer/audience
// checks, and role enforcement before spinning up a full Keycloak server.
// Never use this in production — swap stack.identity to "keycloak" in
// config.yaml when connecting to Keycloak.
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"flag"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const keyID = "dev-key-1"

type tokenRequest struct {
	Sub   string   `json:"sub"`
	Email string   `json:"email"`
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

func main() {
	addr := flag.String("addr", ":8090", "listen address")
	issuer := flag.String("issuer", "http://localhost:8090", "iss claim for minted JWTs")
	audience := flag.String("audience", "shop-api", "aud claim for minted JWTs")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	// Generate an ephemeral 2048-bit RSA key pair in memory on start-up.
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Error("failed to generate RSA key", slog.Any("error", err))
		os.Exit(1)
	}

	jwksBody, err := marshalJWKS(&privKey.PublicKey, keyID)
	if err != nil {
		log.Error("failed to encode JWKS", slog.Any("error", err))
		os.Exit(1)
	}

	mux := http.NewServeMux()

	// Standard JWKS endpoint fetched by dx-common-go's oidc/keycloak driver.
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBody)
	})

	// Simple token mint endpoint for local CLI testing.
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		var req tokenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		if req.Sub == "" {
			req.Sub = "user-alice"
		}
		if req.Email == "" {
			req.Email = "alice@example.com"
		}
		if req.Name == "" {
			req.Name = "Alice Shopper"
		}
		if len(req.Roles) == 0 {
			req.Roles = []string{"customer"}
		}

		now := time.Now().UTC()
		// Mirror Keycloak's realm_access.roles claim shape so the server sees
		// identical claims whether tokens come from devauth or Keycloak.
		claims := jwt.MapClaims{
			"sub":   req.Sub,
			"iss":   *issuer,
			"aud":   *audience,
			"iat":   now.Unix(),
			"nbf":   now.Unix(),
			"exp":   now.Add(time.Hour).Unix(),
			"email": req.Email,
			"name":  req.Name,
			"realm_access": map[string]any{
				"roles": req.Roles,
			},
		}

		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		tok.Header["kid"] = keyID
		signed, err := tok.SignedString(privKey)
		if err != nil {
			http.Error(w, "failed to sign token", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tokenResponse{
			AccessToken: signed,
			TokenType:   "Bearer",
			ExpiresIn:   3600,
		})
	})

	log.Info("devauth listening",
		slog.String("addr", *addr),
		slog.String("jwks_url", *issuer+"/.well-known/jwks.json"),
	)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil { //dxvet:allow ownserver local learning mock OIDC issuer; never deployed as a DX service
		log.Error("devauth stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func marshalJWKS(pub *rsa.PublicKey, kid string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"keys": []map[string]any{
			{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": kid,
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			},
		},
	})
}
