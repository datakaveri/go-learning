---
title: "DX Dataset Vault Tutorial — 1. Overview & Data Exchange Concepts"
sidebar_label: "1. Overview & DX Concepts"
description: Build a production-grade Data Exchange service step by step using dx-common-go (dev-next) and profile.DX(), with envelopes, urn:dx errors, organisation isolation, MinIO/S3, OpenAPI drift checks, and audit logs.
---

# Build a DX Service: Overview & Data Exchange Concepts

:::note[Next-gen SDK (`dev-next`)]
This tutorial uses the **`dev-next`** branch of `dx-common-go`. All seven next-gen SDK phases are complete on
`dev-next`, while promotion to `dev` and `v1.0.0` tagging wait for team review and full testing. Until `v1.0.0` is
tagged, `go.mod` points to your local `dx-common-go` checkout with `replace` lines, which you remove once `v1.0.0` is
published. See [What is dev-next?](../index.md).
:::

In [Tutorial 1: Plain Shop](../plain-shop/01-overview.md), we built a standalone e-commerce API using
`profile.Plain()` — plain JSON responses, standard RFC 9457 errors, and zero platform conventions.

Now we build a **Data Exchange (DX)** service using **`profile.DX()`**. Every Go service in the Data Exchange fleet
uses this same profile so that browsers, mobile apps, the API Gateway, and audit pipelines all see one consistent
contract across twenty-plus microservices.

## 1. Data Exchange concepts in plain words

If you are new to the Data Exchange platform (see also
[Core Concepts](https://datakaveri.github.io/cdpg-docs/docs/concepts/core-concepts),
[Glossary](https://datakaveri.github.io/cdpg-docs/docs/resources/glossary), and
[CDPG Go platform orientation](../../architecture/platform-orientation.mdx)), five everyday terms appear throughout
this tutorial:

| Term | Plain-English meaning | How it shows up in code |
|---|---|---|
| **Organisation** | A real-world agency or company on the Data Exchange (for example, *City Mobility Board* or *Clean Air Agency*). | Every Provider's token carries `organisation_id` (`in.Org`) and `organisation_name` (`in.OrgName`). A service must keep one organisation's private drafts isolated from another's. |
| **Provider / Consumer / COS Admin** | The standard Data Exchange roles. **Providers** publish datasets for their organisation; **Consumers** discover and download published data; **COS Admin** (Catalogue & Operations Server Admin) administers the platform. | `platform/profile/dxaccess` exports the exact constants (`dxaccess.RoleProvider`, `dxaccess.RoleConsumer`, `dxaccess.RoleCosAdmin`). |
| **URN (`urn:dx:...`)** | A **Uniform Resource Name** — a structured, machine-readable label that names the *kind* of response or error without relying on fragile English wording. Successes use your service's namespace (`urn:dx:datasets:success`, `urn:dx:datasets:created`); errors use fleet-wide namespaces (`urn:dx:as:Forbidden`, `urn:dx:rs:ResourceNotFound`). | Pass `httpx.WithURNs("datasets")` on your handlers; the SDK generates every success and error URN automatically. See [Error Responses](https://datakaveri.github.io/cdpg-docs/docs/api-reference/error-responses). |
| **DX Response Envelope** | A consistent JSON wrapper around every JSON API response: `{ "type": "urn:dx:...", "title": "...", "result": ..., "paginationInfo": ... }`. Clients parse one shape across every DX service. | Automatic under `profile.DX()`. Your handler still returns a plain Go struct (`Dataset`) or `paging.Page[Dataset]`. |
| **API Gateway & Workload Identity** | In production, external traffic enters through **`dx-gateway-go`**, which verifies the user's token and forwards `X-Subject-*` headers alongside a **workload token** proving *which service* is speaking. Services never trust unsigned headers without verifying the calling workload. | `stack.identity: dx` wires `auth`, `jwt`, and `workload_verifier` together. See [API Gateway](https://datakaveri.github.io/cdpg-docs/docs/components/api-gateway) and [Authentication and workload identity](../../integrations/identity.md). |

## 2. `profile.Plain()` vs `profile.DX()`

One of the biggest benefits of `dx-common-go` is that your **business code barely changes** between a plain API and a
DX service. The profile swaps the platform conventions around your handlers:

| Capability | Plain Shop (`profile.Plain()`) | DX Dataset Vault (`profile.DX()`) |
|---|---|---|
| **JSON success response** | Bare JSON (`{"id":"..."}` or `[...]`) | DX envelope (`{"type":"urn:dx:datasets:success","title":"Success","result":...}`) |
| **JSON error response** | RFC 9457 (`{"code":"ERR_NOT_FOUND","status":404,...}`) | DX problem (`{"type":"urn:dx:rs:ResourceNotFound","title":"Not Found","detail":"..."}`) |
| **List pagination** | Simple slice or custom paging | Standard `paging.Page[T]` + `filter.Spec` → automatic `paginationInfo` |
| **Identity** | Off by default (`oidc` / `keycloak` opt-in) | **`dx` on by default**: gateway headers + workload verifier + Keycloak JWT |
| **OpenAPI & Gateway policy** | Optional | Embedded `openapi.yaml` with `x-dx-authz` + `drift.AssertNoDrift` test |
| **Audit trail** | Custom logs | `platform/audit` middleware emitting DX `user_activity_audit_log` records |
| **Standards enforcement** | Standard Go tools | `dx lint config` + `golangci-lint` + `dx vet` |

## 3. What we are building: DX Dataset Vault

We will build **`dx-datasets-go`**, a focused, realistic DX service and a Go CLI client that tests it end to end:

- **Register & publish datasets** (`POST /dx/v1/datasets`, `POST /dx/v1/datasets/{id}/publish`): Providers create draft
  datasets stamped with their verified organisation and publish them once ready. Another organisation's Provider is
  blocked with `403 Forbidden`.
- **Discover datasets safely** (`GET /dx/v1/datasets`, `GET /dx/v1/datasets/{id}`): Strict DX list contract supporting
  `?page=1&size=10&sort=createdAt:desc&status=published&category=mobility&search=...`. Consumers only see published
  datasets; Providers see published datasets plus their own organisation's drafts.
- **Upload & stream sample files** (`PUT /dx/v1/datasets/{id}/file`, `GET /dx/v1/datasets/{id}/file`): Sample CSV/JSON
  files stored in **MinIO** (S3-compatible object storage) via `drivers/s3` and streamed back outside the JSON envelope.
- **OpenAPI, Audit & Lint Kit:** Interactive `/docs`, automatic request validation, `AssertNoDrift` policy verification,
  DX audit events over RabbitMQ (`drivers/amqp`), and `dx lint config` + `dx vet`.

~~~mermaid
flowchart LR
    C["Go CLI Client<br/>(cmd/client)"] -->|"1. Fetch DX JWT<br/>(roles + organisation_id)"| A["DX Identity<br/>(cmd/devauth or Keycloak)"]
    C -->|"2. HTTP /dx/v1/*<br/>Bearer JWT (or via dx-gateway-go)"| S["DX Dataset Vault<br/>(cmd/server · profile.DX)"]
    S -->|"JWKS public keys"| A
    S -->|"3. Metadata, paging &amp;<br/>org isolation"| P[("PostgreSQL 16<br/>datasets")]
    S -->|"4. Stream CSV/JSON files"| M[("MinIO (S3)<br/>datasets bucket")]
    S -->|"5. Async audit records<br/>user_activity_audit_log"| R[("RabbitMQ 3.13<br/>auditing exchange")]
~~~

## 4. How this tutorial progresses

Just like Plain Shop, we add each layer only when a real need asks for it:

1. **Overview & Data Exchange Concepts** (this page)
2. **[Setup, PostgreSQL Seed & DX Envelopes](02-setup-and-dx-envelopes.md):** Boot `profile.DX()` with PostgreSQL only
   and see DX envelopes and `urn:dx` errors live.
3. **[DX Identity, Roles & Organisation Isolation](03-dx-identity-and-orgs.md):** Configure `stack.identity: dx`,
   `dxaccess` roles, multi-organisation isolation, local `cmd/devauth`, Keycloak, and `dx-gateway-go` workload mode.
4. **[Strict DX List Endpoints: Paging, Sorting & Filtering](04-list-contracts-and-paging.md):** Build safe, allowlisted
   list endpoints returning `paginationInfo`.
5. **[Why Object Storage? MinIO/S3 File Exchange](05-minio-file-storage.md):** Keep files out of Postgres using
   `drivers/s3`, `httpx.HandleRaw`, and `httpx.Streaming()`.
6. **[OpenAPI Drift Guard & DX Audit Trail](06-openapi-and-audit.md):** Add `openapi.yaml` with `x-dx-authz`,
   `AssertNoDrift`, and `platform/audit` on RabbitMQ.
7. **[Hands-On: The DX Enforcement Kit in Action](07-enforcement-kit-hands-on.md):** Complete allowed-vs-forbidden
   reference plus a live step-by-step lab breaking rules on purpose with `golangci-lint`, `dx vet`, and the ratchet.
8. **[Go CLI Client, End-to-End Testing & Recap](08-client-and-testing.md):** Run all 11 live checks, inspect logs and
   Swagger UI, and test zero-container memory mode.

Every file shown in this tutorial is compiled, linted with `dx lint config` + `dx vet`, and live-verified in this
repository under `examples/dx-datasets-go/`. Want to understand how `platform/` interfaces and opt-in `drivers/` modules
connect under the hood first? Read
[SDK Architecture (`dx-common-go-docs`)](https://datakaveri.github.io/dx-common-go-docs/next/architecture) and
[Profiles Reference (`dx-common-go-docs`)](https://datakaveri.github.io/dx-common-go-docs/next/profiles).

Next: [Part 2 — Setup, PostgreSQL Seed & DX Envelopes](02-setup-and-dx-envelopes.md).
