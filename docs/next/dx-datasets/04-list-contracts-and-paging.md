---
title: "DX Dataset Vault Tutorial — 4. Strict DX List Endpoints: Paging, Sorting & Filtering"
sidebar_label: "4. Paging, Sorting & Filtering"
description: Build safe, strictly validated DX list endpoints with platform/paging, platform/filter, dxsql.ListSchema, and automatic paginationInfo envelopes.
---

# Strict DX List Endpoints: Paging, Sorting & Filtering

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status.
:::

Every real Data Exchange service has list endpoints — *"show me published mobility datasets, newest first, page 1 of
20"*. Hand-coding query parsing usually introduces three subtle production bugs (see also
[Keeping a list contract](../list-contracts.md)):

1. **Silent typos widen results:** A client sends `?staus=published` (misspelled `status`). A naive handler ignores the
   unknown query parameter and returns **drafts** instead of failing loudly with `400 Bad Request`.
2. **SQL injection via `?sort=`:** Passing a client-supplied sort string straight into `ORDER BY` lets an attacker probe
   or inject SQL identifiers.
3. **Unstable pages:** Paginating with `ORDER BY created_at DESC` alone can repeat or skip rows when two records share
   the same timestamp, because PostgreSQL has no deterministic tie-breaker.

`dx-common-go` eliminates all three with a clean three-part pipeline: **`filter.Spec`** (HTTP contract) →
**`httpx.ListContract`** (automatic strict binding) → **`dxsql.ListSchema`** (safe SQL compilation).

## 1. Declare the filter contract and SQL mapping

In `internal/datasets/models.go`, define two small package-level values:

```go title="internal/datasets/models.go (filter spec + SQL list schema)"
// Storage-neutral filter keys connect the HTTP query contract (ListFilterSpec)
// to the SQL compiler (ListSchema) without exposing column names in URLs.
const (
    FilterStatus   filter.Key = "status"
    FilterCategory filter.Key = "category"
    FilterSearch   filter.Key = "search"
)

// ListFilterSpec declares the exact query filters GET /dx/v1/datasets accepts.
// Unknown query parameters or values outside Allowed(...) are rejected with 400
// rather than silently widening the query.
var ListFilterSpec = filter.MustNew([]filter.Field{
    filter.StringSet("status", FilterStatus, filter.Allowed(StatusDraft, StatusPublished)),
    filter.StringSet("category", FilterCategory, filter.Allowed("mobility", "environment", "energy", "weather")),
    filter.Text("search", FilterSearch, filter.MaxLength(120)),
})

// ListSchema maps the storage-neutral filter and sort keys onto PostgreSQL
// columns. Keeping this mapping in the persistence layer ensures user input
// never reaches a SQL identifier position.
var ListSchema = dxsql.ListSchema{
    Fields: map[filter.Key]dxsql.FilterField{
        FilterStatus:   {Column: "status", Mode: dxsql.MatchEqualAny},
        FilterCategory: {Column: "category", Mode: dxsql.MatchEqualAny},
        FilterSearch:   {Column: "title", Mode: dxsql.MatchContains},
    },
    Sort: dxsql.Sortable{
        "createdAt": "created_at",
        "title":     "title",
        "category":  "category",
    },
    DefaultOrder: []dxsql.Order{dxsql.Desc("created_at")},
    TieBreak:     dxsql.Asc("id"),
}
```

Look at what this gives you automatically:

- **Repeated enum filters:** `?category=mobility&category=energy` safely compiles to `category = ANY($1)`.
- **Safe substring search:** `?search=bus` uses `dxsql.MatchContains`, escaping `%` and `_` automatically so a user
  cannot trigger expensive wildcard scans.
- **Allowlisted sorting:** `?sort=createdAt:desc` (or multi-field `?sort=category:asc;createdAt:desc`) maps through
  `dxsql.Sortable` onto typed `dxsql.Column` identifiers; any unknown sort field returns `400 Bad Request`.
- **Deterministic tie-breaking:** `TieBreak: dxsql.Asc("id")` appends `id ASC` to every query so pages never repeat or
  skip rows.

## 2. Implement `httpx.ListContract` on the request struct

In `internal/datasets/handler.go`, implement two tiny methods on `listRequest` so `httpx.Handle` parses and validates
`page`, `size`, `sort`, and your declared filters **before** your handler runs:

```go title="internal/datasets/handler.go (ListContract handler)"
type listRequest struct {
    httpx.Actor
    params paging.Params
    filter filter.Request
}

func (*listRequest) FilterSpec() *filter.Spec { return &ListFilterSpec }

func (r *listRequest) SetList(p paging.Params, f filter.Request) {
    r.params = p
    r.filter = f
}

func (h *Handler) list(ctx context.Context, in listRequest) (paging.Page[Dataset], error) {
    return h.svc.List(ctx, in.Subject, in.params, in.filter)
}
```

## 3. Compile predicates and compose organisation visibility

In `internal/datasets/service.go`, compile the validated filters and append `visibilityPred(actor)`:

```go title="internal/datasets/service.go (List)"
func (s *Service) List(
    ctx context.Context,
    actor identity.Subject,
    params paging.Params,
    fr filter.Request,
) (paging.Page[Dataset], error) {
    preds, orders, err := ListSchema.Compile(fr, params.Sort)
    if err != nil {
        return paging.Page[Dataset]{}, err
    }
    // Always append the visibility rule so a caller's query filters can narrow
    // results, never widen them to see another organisation's private drafts.
    if vis := visibilityPred(actor); !vis.IsZero() {
        preds = append(preds, vis)
    }
    return s.repo.Where(preds...).Order(orders...).Paged(ctx, params.Request)
}
```

## 4. See the live DX paged response and strict rejection

When a Consumer calls `GET /dx/v1/datasets?page=1&size=2&sort=createdAt:desc&status=published`, `profile.DX()` detects
the returned `paging.Page[Dataset]` and automatically emits the standard DX `paginationInfo` block (never returning
`null` for an empty page — always `[]`):

```json title="200 OK — DX paged envelope"
{
    "type": "urn:dx:datasets:success",
    "title": "Success",
    "result": [
        {
            "id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2",
            "title": "Urban Air Quality Index Stations",
            "category": "environment",
            "status": "published",
            "orgName": "Clean Air Agency"
        },
        {
            "id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
            "title": "City Bus Live Ridership 2026",
            "category": "mobility",
            "status": "published",
            "orgName": "City Mobility Board"
        }
    ],
    "paginationInfo": {
        "page": 1,
        "size": 2,
        "totalCount": 2,
        "totalPages": 1,
        "hasNext": false,
        "hasPrevious": false
    }
}
```

And if a client sends a misspelled or unknown query parameter (`GET /dx/v1/datasets?bogus=1`), the SDK rejects it
immediately with `400 Bad Request`:

```json title="400 Bad Request — strict query rejection"
{
    "type": "urn:dx:as:InvalidParamValue",
    "title": "Bad Request",
    "detail": "paging: bogus: unknown query parameter"
}
```

Next: Providers now want to attach real CSV and JSON sample files to their datasets. Let's see why files do not belong
in PostgreSQL and wire MinIO/S3 in [Part 5 — Why Object Storage? MinIO/S3 File Exchange](05-minio-file-storage.md).
