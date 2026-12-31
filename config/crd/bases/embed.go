// Package bases embeds the generated CRDs, so that dry-run can validate a
// resource against exactly the schema the API server uses on kubectl apply.
// The YAML files are written by controller-gen (make manifests).
package bases

import "embed"

// FS holds every CRD in this directory.
//
//go:embed *.yaml
var FS embed.FS
