// Package api has the documented contracts: the REST interface and the protocol of the nodes.
package api

import _ "embed"

// OpenAPI is the description of the REST interface.
//
//go:embed openapi.json
var OpenAPI []byte
