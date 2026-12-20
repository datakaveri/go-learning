// Package dxdatasets holds embedded SQL migrations and the OpenAPI contract
// shared by the server and drift tests.
package dxdatasets

import "embed"

// Migrations contains the numbered schema and seed SQL files.
//
//go:embed migrations/*.sql
var Migrations embed.FS

// OpenAPISpec is the embedded OpenAPI 3.0 contract. Shipping it inside the
// binary keeps /docs, runtime validation, and AssertNoDrift aligned.
//
//go:embed openapi.yaml
var OpenAPISpec []byte
