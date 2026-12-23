// Package picture carries one million8 word for each of 144 video tiles.
// The default and only profile for these sessions is million8/v1. It uses
// an independent stream/v1 vocabulary, leaving existing Fari readers intact.
package picture

import (
	_ "embed"

	"github.com/WillBeebe/fari/wire/million"
)

const (
	Profile = million.Profile
	// Bundle binds the exact schema bytes and profile to the signed stream.
	// Both endpoints must pin the same version out of band.
	Bundle = "08636f50511e885fe226b169b2f21032fc60390ad391e1cef9c61265cb06412b"
)

// The canonical UTF-8 JSON, including its terminal newline.
//
//go:embed picture-v1.json
var schema string

// Schema returns the immutable contract used for this version.
func Schema() string { return schema }
