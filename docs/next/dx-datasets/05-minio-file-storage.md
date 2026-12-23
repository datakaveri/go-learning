---
title: "DX Dataset Vault Tutorial — 5. Why Object Storage? MinIO/S3 File Exchange"
sidebar_label: "5. MinIO/S3 File Exchange"
description: Store dataset sample CSV and JSON files in MinIO/S3 using drivers/s3, upload safely with httpx.BodyReader, and stream downloads with httpx.HandleRaw and httpx.Streaming().
---

# Why Object Storage? MinIO/S3 File Exchange

:::note[Next-gen SDK (`dev-next`)]
This page teaches `dx-common-go` on `dev-next`. See [Overview](01-overview.md) for current release status, or read
[SDK Architecture](https://datakaveri.github.io/dx-common-go-docs/next/architecture) in `dx-common-go-docs` for the
step-by-step walkthrough of how `drivers/s3` implements `platform/storage.Store`.
:::

Now Providers can register and publish dataset metadata — but data consumers want actual **files** (CSV tables,
GeoJSON maps, JSON samples).

## 1. Why files do not belong in PostgreSQL

A common beginner temptation is adding a `file_bytes BYTEA` column to the `datasets` table in PostgreSQL. That works
for a 5 KB test and hurts badly in production:

- **Bloated backups and slow queries:** Large binary blobs crowd PostgreSQL's shared memory buffer pool, pushing hot
  metadata rows and indexes out of RAM and turning fast backups into gigabyte transfers.
- **High memory spikes:** Reading a 50 MB blob through SQL buffers the whole file in Go memory instead of streaming it
  chunk by chunk.

The production pattern (used by DX's [File Exchange](https://datakaveri.github.io/cdpg-docs/docs/components/file-exchange))
splits the two jobs:

- **PostgreSQL** stores small, searchable **metadata** (`file_key`, `file_name`, `file_content_type`, `file_size`).
- **Object Storage** (**MinIO** locally, **Amazon S3** or any S3-compatible store in production) stores the raw file
  bytes under an object key like `orgs/<org_id>/datasets/<dataset_id>/metro-footfall.csv`.

~~~mermaid
flowchart LR
    P["Provider: PUT /dx/v1/datasets/{id}/file"] --> S["dx-datasets-go"]
    S -->|"1. Stream bytes to bucket"| M[("MinIO / S3<br/>datasets bucket")]
    S -->|"2. Save file_key &amp; size"| DB[("PostgreSQL<br/>datasets table")]
    C["Consumer: GET /dx/v1/datasets/{id}/file"] --> S
    S -->|"3. Check visibility in PG<br/>4. Stream raw file via httpx.Blob"| C
~~~

## 2. Add MinIO to Docker and opt into `drivers/s3`

### Step A: Add MinIO + automatic bucket setup to `compose.yaml`

The `minio` container runs the S3-compatible server on port `9000` (and its web console on `9001`), while the one-shot
`minio-init` container creates the `datasets` bucket automatically:

```yaml title="compose.yaml (adding MinIO)"
  minio:
    image: cgr.dev/chainguard/minio:latest
    command: ["server", "/data", "--console-address", ":9001"]
    environment:
      MINIO_ROOT_USER: minioadmin
      MINIO_ROOT_PASSWORD: minioadmin-local
    ports:
      - "9000:9000"
      - "9001:9001"
    healthcheck:
      test: ["CMD-SHELL", "exec 3<>/dev/tcp/127.0.0.1/9000"]
      interval: 5s
      timeout: 3s
      retries: 10

  minio-init:
    image: cgr.dev/chainguard/minio-client:latest-dev
    depends_on:
      minio:
        condition: service_healthy
    entrypoint: ["/bin/sh", "-c"]
    command:
      - |
        mc alias set local http://minio:9000 minioadmin minioadmin-local &&
        mc mb --ignore-existing local/datasets
```

### Step B: Opt into the `drivers/s3` nested module

Because the AWS SDK for S3 is large (~10 MB), `dx-common-go` keeps it in an opt-in nested module (`drivers/s3`). Add it
using `go get` (or `go mod edit` for a local checkout):

```bash
# From GitHub (dev-next today, or @v1.0.0 once tagged):
go get github.com/datakaveri/dx-common-go/drivers/s3@dev-next

# Or against a local dx-common-go checkout (no manual go.mod editing):
go mod edit -require=github.com/datakaveri/dx-common-go/drivers/s3@v0.0.0
go mod edit -replace=github.com/datakaveri/dx-common-go/drivers/s3=../../../cdpg-claude/dx-common-go/drivers/s3
go mod tidy
```

### Step C: Enable `storage: minio` in `config.yaml`

```yaml title="config.yaml (enabling MinIO)"
stack:
  storage: minio

minio:
  endpoint: localhost:9000
  access_key_id: minioadmin
  secret_access_key: minioadmin-local
  bucket: datasets
  use_ssl: false
```

Notice one subtle SDK safety guarantee: at start-up, `drivers/s3` immediately verifies that the `datasets` bucket
exists and is readable — if the bucket is missing or credentials are wrong, the service fails fast at boot instead of
failing on the first user upload!

## 3. Upload and download files through `platform/storage.Store`

Your `Service` depends only on the standard **`storage.Store`** interface (`app.Storage()`) — never on an AWS or MinIO
client type.

### Service methods (`internal/datasets/service.go`)

```go title="internal/datasets/service.go (UploadFile & DownloadFile)"
func (s *Service) UploadFile(
    ctx context.Context,
    actor identity.Subject,
    id, fileName, contentType string,
    data []byte,
) (Dataset, error) {
    if len(data) == 0 {
        return Dataset{}, errors.Validation("file body cannot be empty")
    }
    ds, err := s.repo.Get(ctx, id)
    if err != nil {
        return Dataset{}, err
    }
    if err := requireOrgOwner(actor, ds); err != nil {
        return Dataset{}, err
    }

    // path.Base strips directory traversal segments like "../" before building an S3 key.
    cleanName := sanitizeFileName(fileName)
    key := fmt.Sprintf("orgs/%s/datasets/%s/%s", ds.OrgID, ds.ID, cleanName)

    if err := s.files.Put(ctx, key, bytes.NewReader(data), int64(len(data)), contentType); err != nil {
        return Dataset{}, fmt.Errorf("store dataset file: %w", err)
    }

    return s.repo.UpdateByID(ctx, ds.ID, map[dxsql.Column]any{
        "file_key":          key,
        "file_name":         cleanName,
        "file_content_type": contentType,
        "file_size":         int64(len(data)),
    })
}

func (s *Service) DownloadFile(
    ctx context.Context,
    actor identity.Subject,
    id string,
) (io.ReadCloser, storage.Object, string, error) {
    ds, err := s.Get(ctx, actor, id)
    if err != nil {
        return nil, storage.Object{}, "", err
    }
    if ds.FileKey == "" {
        return nil, storage.Object{}, "", errors.NotFound("no sample file uploaded for this dataset")
    }
    r, obj, err := s.files.Get(ctx, ds.FileKey)
    if err != nil {
        if stderrors.Is(err, storage.ErrNotFound) {
            return nil, storage.Object{}, "", errors.NotFound("dataset file missing from storage")
        }
        return nil, storage.Object{}, "", err
    }
    return r, obj, ds.FileName, nil
}
```

### Non-JSON upload & streaming download handlers (`internal/datasets/handler.go`)

Two special `platform/http` helpers shine here:

1. **Uploading non-JSON bytes (`httpx.Binder` + `httpx.BodyReader`):** Because `PUT /dx/v1/datasets/{id}/file` sends
   raw `text/csv` rather than JSON, `uploadRequest` implements `httpx.Binder` and reads via **`httpx.BodyReader(r)`**
   so the SDK's `server.max_body_bytes` cap is still enforced automatically!
2. **Streaming downloads outside the DX envelope (`httpx.HandleRaw` + `httpx.Streaming()` + `httpx.Blob`):** A CSV
   download cannot be wrapped inside `{ "type": "urn:dx:...", "result": ... }`. `httpx.HandleRaw` streams raw bytes
   straight to the client, and `httpx.Streaming()` exempts the route from the request timeout and response-buffering
   compression so large files stream cleanly:

```go title="internal/datasets/handler.go (upload & streaming download)"
httpx.PUT("/{id}/file", httpx.Handle(h.uploadFile, urns), httpx.Roles(writeRoles...), httpx.OpID("uploadDatasetFile")),
httpx.GET("/{id}/file", httpx.HandleRaw(h.downloadFile, urns), httpx.Roles(readRoles...), httpx.Streaming(), httpx.OpID("downloadDatasetFile")),
```

```go title="internal/datasets/handler.go (downloadFile)"
func (h *Handler) downloadFile(ctx context.Context, in getRequest) (httpx.Response, error) {
    reader, obj, fileName, err := h.svc.DownloadFile(ctx, in.Subject, in.DatasetID)
    if err != nil {
        return nil, err
    }
    audit.SetAction(ctx, "DOWNLOAD_DATASET_FILE")
    return httpx.ResponseFunc(func(w http.ResponseWriter, r *http.Request) error {
        w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFileName(fileName)+"\"")
        return httpx.Blob(obj.ContentType, obj.Size, reader).Write(w, r)
    }), nil
}
```

### Zero-MinIO testing with `STACK_STORAGE=memory`

Because `Service` only sees `storage.Store`, you can run the exact same compiled server without a MinIO container:

```bash
STACK_STORAGE=memory go run ./cmd/server
```

Next: let's lock our HTTP routes to an **OpenAPI 3.0** contract with `AssertNoDrift` and wire **DX audit records**
over RabbitMQ in [Part 6 — OpenAPI Drift Guard & DX Audit Trail](06-openapi-and-audit.md).
