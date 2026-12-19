// Package plainshop holds embedded SQL migrations shared by the server and tests.
package plainshop

import "embed"

// Migrations contains the numbered schema and seed SQL files.
// Embedding them in the binary means a deploy never ships code without its SQL.
//
//go:embed migrations/*.sql
var Migrations embed.FS
