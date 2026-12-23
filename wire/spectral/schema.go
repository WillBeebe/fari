// Package spectral carries 24 relative audio band levels per observation.
// The default and only profile for these sessions is million8/v1. It uses
// an independent stream/v1 vocabulary, leaving existing Fari readers intact.
package spectral

import (
	_ "embed"

	"github.com/WillBeebe/fari/wire/million"
)

const (
	Profile = million.Profile
	// Bundle binds the exact schema bytes and profile to the signed stream.
	// Both endpoints must pin the same version out of band.
	Bundle = "f4610d135203c8d3c254a30449d5ec1fe024e156216c08319954a0abd29431ac"
)

// The canonical UTF-8 JSON, including its terminal newline.
//
//go:embed spectral-v1.json
var schema string

// Schema returns the immutable contract used for this version.
func Schema() string { return schema }
