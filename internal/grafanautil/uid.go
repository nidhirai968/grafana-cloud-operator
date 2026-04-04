package grafanautil

import (
	"crypto/sha1"
	"fmt"
)

// GenerateStableUID returns a stable UID based on namespace and name
func GenerateStableUID(namespace, name string) string {
	raw := fmt.Sprintf("%s-%s", namespace, name)
	hash := sha1.Sum([]byte(raw))
	return fmt.Sprintf("%x", hash)[:40]
}
