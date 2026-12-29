package grafanautil

import (
	"crypto/sha1" //nolint:gosec // used for a stable identifier, not for security
	"crypto/sha256"
	"encoding/hex"
)

// GenerateStableUID returns a 40-character UID derived from namespace and name.
// Used for dashboards and alert rules, whose UIDs may be up to 40 characters.
// It must never change: existing resources in Grafana are found by this UID.
func GenerateStableUID(namespace, name string) string {
	hash := sha1.Sum([]byte(namespace + "-" + name)) //nolint:gosec
	return hex.EncodeToString(hash[:])
}

// GenerateSLOUID returns a 20-character UID for an SLO. The SLO API limits
// UIDs to 21 characters. It must never change, for the same reason as above.
func GenerateSLOUID(namespace, name string) string {
	hash := sha256.Sum256([]byte(namespace + "/" + name))
	return hex.EncodeToString(hash[:])[:20]
}
