-- Dataset metadata table owned by the DX Dataset Vault service.
CREATE TABLE IF NOT EXISTS datasets (
    id                TEXT PRIMARY KEY,
    title             TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    category          TEXT NOT NULL CHECK (category IN ('mobility', 'environment', 'energy', 'weather')),
    status            TEXT NOT NULL CHECK (status IN ('draft', 'published')),
    org_id            TEXT NOT NULL,
    org_name          TEXT NOT NULL,
    owner_id          TEXT NOT NULL,
    file_key          TEXT NOT NULL DEFAULT '',
    file_name         TEXT NOT NULL DEFAULT '',
    file_content_type TEXT NOT NULL DEFAULT '',
    file_size         BIGINT NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_datasets_org_status_created
    ON datasets (org_id, status, created_at DESC);
