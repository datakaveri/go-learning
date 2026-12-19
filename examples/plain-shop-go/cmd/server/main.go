// Command server runs the Plain Shop API using dx-common-go's plain profile,
// PostgreSQL for inventory and orders, JWT/Keycloak for authentication,
// RabbitMQ (drivers/amqp) for asynchronous order events, and Redis
// (drivers/redis) for caching hot product reads.
package main

import (
	"context"
	"net/http"
	"time"

	"github.com/datakaveri/dx-common-go/drivers/amqp"
	redisdriver "github.com/datakaveri/dx-common-go/drivers/redis"
	"github.com/datakaveri/dx-common-go/platform/bootstrap"
	"github.com/datakaveri/dx-common-go/platform/config"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/observability/metrics"
	"github.com/datakaveri/dx-common-go/platform/profile"

	plainshop "github.com/datakaveri/plain-shop-go"
	"github.com/datakaveri/plain-shop-go/internal/shop"
)

// Config embeds the SDK's standard server, logging, database, and stack
// settings. Add any shop-specific settings beside config.Base as the app grows.
type Config struct {
	config.Base `mapstructure:",squash"`
}

func main() {
	bootstrap.Run(bootstrap.Spec[Config]{
		Name: "plain-shop",
		// Plain profile: PostgreSQL + plain JSON + RFC 9457 errors + OIDC/Keycloak.
		// Adding amqp.RabbitMQ and redisdriver.Redis opts into only the broker
		// and cache driver modules — AWS and Elasticsearch stay out of go.mod.
		Profile: profile.Plain().With(amqp.RabbitMQ, redisdriver.Redis),
		Deps: func(*Config) bootstrap.Deps {
			return bootstrap.Deps{
				Migrations: bootstrap.Migrations(
					plainshop.Migrations,
					"migrations",
					"schema_migrations_plain_shop",
				),
			}
		},
		Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
			// Namespace keys under "plain-shop:products:<id>" with a 60s TTL.
			productCache := app.Cache().Namespace("products").TTL(time.Minute)

			svc := shop.NewService(
				app.Database(),
				app.Transactions(),
				productCache,
				app.Events(),
				app.Logger,
			)

			// Subscribe the fulfillment consumer before serving traffic.
			// When stack.events is "rabbitmq" this consumes a durable queue;
			// when STACK_EVENTS=memory it runs in-process for fast local tests.
			if err := shop.OrderPlacedTopic.Subscribe(
				app.Events(),
				"fulfillment",
				svc.HandleOrderPlaced,
			); err != nil {
				return nil, err
			}

			handler := shop.NewHandler(svc)
			return httpx.NewRouter(
				httpx.RouterSpec{
					Base:    "/api",
					App:     app,
					Metrics: metrics.Handler(),
				},
				handler.Routes()...,
			), nil
		},
	})
}
