// Package datasets implements a DX Dataset Vault service using profile.DX(),
// organisation isolation, strict list contracts, MinIO/S3 file exchange,
// OpenAPI drift detection, and DX audit records.
package datasets

import (
	"time"

	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/filter"
)

// Dataset statuses control who can discover and download a dataset.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
)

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

// Dataset is one data asset registered by an organisation on the Data Exchange.
type Dataset struct {
	ID              string    `db:"id" json:"id"`
	Title           string    `db:"title" json:"title"`
	Description     string    `db:"description" json:"description"`
	Category        string    `db:"category" json:"category"`
	Status          string    `db:"status" json:"status"`
	OrgID           string    `db:"org_id" json:"orgId"`
	OrgName         string    `db:"org_name" json:"orgName"`
	OwnerID         string    `db:"owner_id" json:"ownerId"`
	FileKey         string    `db:"file_key" json:"fileKey,omitempty"`
	FileName        string    `db:"file_name" json:"fileName,omitempty"`
	FileContentType string    `db:"file_content_type" json:"fileContentType,omitempty"`
	FileSize        int64     `db:"file_size" json:"fileSize,omitempty"`
	CreatedAt       time.Time `db:"created_at" json:"createdAt"`
}
