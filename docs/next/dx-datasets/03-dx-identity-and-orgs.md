---
title: "DX Dataset Vault Tutorial — 3. DX Identity, Roles & Organisation Isolation"
sidebar_label: "3. DX Identity & Org Isolation"
description: "Wire stack.identity: dx with dxaccess roles, multi-organisation isolation, local devauth or Keycloak JWTs, and production dx-gateway-go workload verification."
---

# DX Identity, Roles & Organisation Isolation

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status.
:::

In Plain Shop, authentication only needed a user ID, email, and a simple `"admin"` role. A **Data Exchange** service
operates in a multi-organisation ecosystem behind an API Gateway, so identity has three extra rules (see also
[Authentication Flow](https://datakaveri.github.io/cdpg-docs/docs/flows/authentication),
[API Gateway](https://datakaveri.github.io/cdpg-docs/docs/components/api-gateway),
[Authentication and workload identity](../../integrations/identity.md), and
[Gateway integration](../../integrations/gateway.md)):

1. **Two ways a request arrives:**
   - **Behind `dx-gateway-go` (production cluster):** The gateway verifies the caller's Keycloak token once, then sends
     `X-Subject-*` headers to your service together with a **workload token** proving the request genuinely came from
     `dx-gateway-go`.
   - **Direct Bearer JWT (local development or operators):** A caller sends `Authorization: Bearer <jwt>` directly to
     your service, verified against Keycloak's JWKS.
2. **Fail-closed workload verification:** `dx-common-go` refuses to boot if `workload_verifier.enforcement` is left
   blank! You must explicitly state `"required"` (production behind gateway) or `"off"` (standalone local mode), so a
   security gate can never accidentally default to off.
3. **Organisation isolation:** A Provider belonging to *Clean Air Agency* (`org_id = 2222...`) must **never** be able
   to publish, overwrite, or view private drafts belonging to *City Mobility Board* (`org_id = 1111...`).

## 1. Configure `stack.identity: dx`

Remove `stack.identity: off` from `config.yaml` — `profile.DX()` turns `identity: dx` on automatically — and add the
three DX identity config blocks (`auth:`, `workload_verifier:`, and `jwt:`):

```yaml title="config.yaml (local standalone DX identity)"
# Local standalone mode: callers send a Bearer JWT directly to this service.
auth:
  trust_subject_headers: false

workload_verifier:
  enforcement: off

jwt:
  enabled: true
  jwks_url: http://localhost:8091/.well-known/jwks.json
  issuer: http://localhost:8091
  audience: dx-datasets
```

When you deploy this **exact same binary** behind `dx-gateway-go` in a DX cluster, you change only `config.yaml` (or
environment variables) — **zero Go code changes**:

```yaml title="config.yaml (production behind dx-gateway-go)"
auth:
  trust_subject_headers: true

workload_verifier:
  enforcement: required
  jwks_url: http://keycloak:8080/realms/dx/protocol/openid-connect/certs
  issuer: http://keycloak:8080/realms/dx
  service: dx-datasets-go
  # Only dx-gateway-go is allowed to assert X-Subject-* headers for end users.
  subject_asserters: ["dx-gateway-go"]

jwt:
  enabled: true
  jwks_url: http://keycloak:8080/realms/dx/protocol/openid-connect/certs
  issuer: http://keycloak:8080/realms/dx
  audience: dx-datasets
```

Notice `subject_asserters: ["dx-gateway-go"]`: even if another internal microservice is compromised, `dx-common-go`
rejects any `X-Subject-*` header that did not arrive from a workload explicitly named in `subject_asserters`.

## 2. Enforce DX roles with `platform/profile/dxaccess`

Never scatter raw strings like `"provider"` or `"cos_admin"` across your codebase. Import
`github.com/datakaveri/dx-common-go/platform/profile/dxaccess` and declare the role gates right on your route table in
`internal/datasets/handler.go`:

```go title="internal/datasets/handler.go (DX role gates)"
readRoles := []string{
    string(dxaccess.RoleProvider),
    string(dxaccess.RoleConsumer),
    string(dxaccess.RoleCosAdmin),
}
writeRoles := []string{
    string(dxaccess.RoleProvider),
    string(dxaccess.RoleCosAdmin),
}
urns := httpx.WithURNs("datasets")

return []httpx.RouteSet{
    httpx.Routes("/datasets",
        httpx.GET("", httpx.Handle(h.list, urns), httpx.Roles(readRoles...), httpx.OpID("listDatasets")),
        httpx.POST("", httpx.Handle(h.create, urns), httpx.Roles(writeRoles...), httpx.OpID("createDataset")),
        httpx.GET("/{id}", httpx.Handle(h.get, urns), httpx.Roles(readRoles...), httpx.OpID("getDataset")),
        httpx.POST("/{id}/publish", httpx.Handle(h.publish, urns), httpx.Roles(writeRoles...), httpx.OpID("publishDataset")),
    ),
}
```

When a **Consumer** calls `POST /dx/v1/datasets`, `httpx.Roles` stops the request before your handler runs and answers
`403 Forbidden` with `"type": "urn:dx:as:Forbidden"`.

## 3. Stamp and enforce organisation isolation

Every verified DX caller arrives in your handler as an embedded **`httpx.Actor`** (`identity.Subject`) carrying:

- `in.ID` — verified user UUID (`sub`)
- `in.Org` — verified organisation UUID (`organisation_id`)
- `in.OrgName` — verified organisation name (`organisation_name`)
- `in.Roles` — verified realm/client roles (`realm_access.roles`)

Use those verified fields inside `internal/datasets/service.go` for **both** reads and writes:

```go title="internal/datasets/service.go (organisation visibility & ownership)"
// visibilityPred returns the SQL visibility filter for actor:
//   - cos_admin sees all datasets;
//   - a Provider sees all published datasets plus their own organisation's drafts;
//   - a Consumer sees published datasets only.
func visibilityPred(actor identity.Subject) dxsql.Pred {
    if actor.HasRole(string(dxaccess.RoleCosAdmin)) {
        return dxsql.Pred{}
    }
    if actor.HasRole(string(dxaccess.RoleProvider)) && actor.Org != "" {
        return dxsql.Or(
            dxsql.Eq("status", StatusPublished),
            dxsql.Eq("org_id", actor.Org),
        )
    }
    return dxsql.Eq("status", StatusPublished)
}

func requireOrgOwner(actor identity.Subject, ds Dataset) error {
    if actor.HasRole(string(dxaccess.RoleCosAdmin)) {
        return nil
    }
    if actor.Org == "" || actor.Org != ds.OrgID {
        return errors.Forbidden("only a provider in the owning organisation may modify this dataset")
    }
    return nil
}
```

Look closely at the two different HTTP status codes we intentionally return:

- **Cross-org write (`Publish` / `UploadFile`):** returns **`403 Forbidden`** (`requireOrgOwner`) because the caller
  tried to modify another organisation's dataset.
- **Hidden draft read (`Get`):** filters by `visibilityPred(actor)` in SQL, so another organisation's unpublished draft
  returns **`404 Not Found`** (`urn:dx:rs:ResourceNotFound`) instead of revealing that the draft ID exists!

And when creating a dataset (`Create`), we stamp `org_id: actor.Org` and `owner_id: actor.ID` directly from the verified
subject — never from the JSON request body:

```go title="internal/datasets/service.go (Create excerpt)"
if actor.Org == "" {
    return Dataset{}, errors.Forbidden("caller token must carry an organisation_id to register datasets")
}

ds, err := s.repo.Insert(ctx, map[dxsql.Column]any{
    "id":          uuid.NewString(),
    "title":       title,
    "description": strings.TrimSpace(in.Description),
    "category":    in.Category,
    "status":      StatusDraft,
    "org_id":      actor.Org,
    "org_name":    orgName,
    "owner_id":    actor.ID,
})
```

## 4. Test locally with `cmd/devauth` or real Keycloak

To test locally without launching a full Keycloak container, `examples/dx-datasets-go/cmd/devauth/main.go` serves a
local RS256 JWKS endpoint on `:8091` and mints tokens carrying `organisation_id`, `organisation_name`, and
`realm_access.roles`.

And whenever you want real **Keycloak**, `examples/dx-datasets-go/keycloak/realm-dx.json` ships a pre-configured `dx`
realm with `organisation_id` / `organisation_name` mappers, the `dx-datasets` audience mapper, and three ready-to-use
users (`priya` for *City Mobility Board*, `rohan` for *Clean Air Agency*, and `meera` as a *Consumer*):

```bash
docker compose --profile keycloak up -d

JWT_JWKS_URL=http://localhost:8081/realms/dx/protocol/openid-connect/certs \
JWT_ISSUER=http://localhost:8081/realms/dx \
JWT_AUDIENCE=dx-datasets \
go run ./cmd/server
```

Next: let's build a rock-solid, strictly validated DX list endpoint with `paginationInfo` in
[Part 4 — Strict DX List Endpoints: Paging, Sorting & Filtering](04-list-contracts-and-paging.md).
