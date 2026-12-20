// Command server runs the DX Dataset Vault service using profile.DX(),
// PostgreSQL for dataset metadata, MinIO/S3 (drivers/s3) for sample files,
// RabbitMQ (drivers/amqp) for DX audit records, and embedded OpenAPI
// validation.
package main

import (
	"context"
	"net/http"

	"github.com/datakaveri/dx-common-go/drivers/amqp"
	s3driver "github.com/datakaveri/dx-common-go/drivers/s3"
	"github.com/datakaveri/dx-common-go/platform/audit"
	"github.com/datakaveri/dx-common-go/platform/bootstrap"
	"github.com/datakaveri/dx-common-go/platform/config"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/http/openapi"
	"github.com/datakaveri/dx-common-go/platform/observability/metrics"
	"github.com/datakaveri/dx-common-go/platform/profile"

	dxdatasets "github.com/datakaveri/dx-datasets-go"
	"github.com/datakaveri/dx-datasets-go/internal/datasets"
)

// Config embeds the standard DX platform settings (server, logging, schema
// mode, OpenAPI, telemetry).
type Config struct {
	config.Base `mapstructure:",squash"`
}

func main() {
	bootstrap.Run(bootstrap.Spec[Config]{
		Name: "dx-datasets-go",
		// profile.DX() turns on PostgreSQL, DX identity (gateway headers +
		// workload verifier + Keycloak JWT), and DX envelopes/urn:dx errors.
		// Opt into only the drivers we use: MinIO (storage) and RabbitMQ (audit).
		Profile: profile.DX().With(amqp.RabbitMQ, s3driver.MinIO),
		Deps: func(*Config) bootstrap.Deps {
			return bootstrap.Deps{
				Migrations: bootstrap.Migrations(
					dxdatasets.Migrations,
					"migrations",
					"schema_migrations_dx_datasets",
				),
			}
		},
		Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
			doc, err := openapi.Load(dxdatasets.OpenAPISpec)
			if err != nil {
				return nil, err
			}

			// Publish DX user_activity_audit_log records on the configured bus
			// (RabbitMQ in compose.yaml, or in-memory when STACK_EVENTS=memory).
			auditor := audit.New(app.Events(), audit.Config{
				Exchange:   "auditing",
				RoutingKey: "user.action",
			}, app.Logger)

			svc := datasets.NewService(
				app.Database(),
				app.Transactions(),
				app.Storage(),
				app.Logger,
			)
			handler := datasets.NewHandler(svc)

			return httpx.NewRouter(
				httpx.RouterSpec{
					Base:       "/dx/v1",
					URNs:       "datasets",
					App:        app,
					Metrics:    metrics.Handler(),
					OpenAPI:    doc.Mount(openapi.FromConfig(app.Cfg.OpenAPI)),
					Middleware: []func(http.Handler) http.Handler{audit.Middleware(auditor, "dx-datasets-go")},
				},
				handler.Routes()...,
			), nil
		},
	})
}
