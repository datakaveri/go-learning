---
title: Next-gen SDK (dev-next)
sidebar_label: What is dev-next?
description: The long-running dev-next branch where dx-common-go becomes the one SDK, and how lessons about it are marked.
---

# Next-gen SDK (`dev-next`)

**Status: Complete on `dev-next` (promotion pending).** All seven next-gen SDK phases are finished on `dev-next`;
promotion to `dev` and `v1.0.0` tagging wait for team review and full end-to-end testing. Nothing in this section is on
`dev` yet.

dx-common-go is becoming the one SDK for DX Go services: one way to do each thing, with the libraries underneath (zap,
chi, pgx, …) hidden behind it so that they can be replaced without touching a service. Because that changes APIs that
every team uses, the work happens on a separate long-running branch, **`dev-next`**, in dx-common-go and in each
service that adopts it. `dev` is merged into `dev-next` regularly, and `dev-next` is merged back into `dev` in one
reviewed step when the fleet is ready.

~~~mermaid
flowchart LR
  F["feature branches<br/>(feat/…)"] -->|pull request| N["dev-next<br/>next-gen SDK + adopting services"]
  D["dev<br/>what every team builds on"] -->|"regular sync"| N
  N -.->|"promotion, once"| D
~~~

The SDK is meant for two kinds of developer: DX service teams, who will get the Data Exchange conventions (response
format, error codes, Keycloak login) by choosing a DX profile, and anyone building a production Go API on Postgres,
who will get a plain profile with none of them. Both profiles exist on `dev-next`; see
[The stack and profiles](stack.md). A service that chooses no profile keeps the DX conventions, as on `dev`.

Every other lesson on this site teaches `dev`. Lessons in this section teach `dev-next`, and each one says so at the
top. When `dev-next` is promoted, they replace the lessons they update.

| Lesson | Updates |
|---|---|
| [Tutorial: Build a plain e-commerce API](plain-shop/01-overview.md) | (new: step-by-step beginner tutorial using `profile.Plain()`, PostgreSQL migrations & seeding, JWT/Keycloak auth, RabbitMQ events via `drivers/amqp`, Redis caching via `drivers/redis`, and a Go CLI client) |
| [Logging with slog](logging.md) | [Structured logging](../module-2-intermediate/05-logging.md) (zap) |
| [Lint kit and analyzers](enforcement-kit.md) | (new: each service had its own lint file) |
| [The stack and profiles](stack.md) | [Bootstrap, configuration, HTTP, and gRPC](../new-service/02-bootstrap-transports.md) (`bootstrap.Deps`) |
| [Moving a package without breaking its users](moving-packages.md) | (new: how Phase 4 moved the legacy packages; type aliases, `internal/`, parity tests) |
| [Changing the parser, keeping the contract](list-contracts.md) | (new: how dx-user-go's list endpoints moved; aliases, stable sort orders, parity tests against a database) |
| [Keeping a library out of your callers' code](library-boundaries.md) | (new: the OpenAPI home; translating a library's errors into your own type, depending on a small interface, parity tests) |

The design, roadmap and decisions behind `dev-next` are in dx-common-go-docs, under *Next-gen SDK (dev-next)*.
