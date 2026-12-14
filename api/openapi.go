// Package openapi holds the hand-written OpenAPI description of Kura's HTTP
// API. internal/api serves it and tests it against the registered routes.
package openapi

import _ "embed"

// Document is api/openapi.yaml.
//
//go:embed openapi.yaml
var Document []byte
