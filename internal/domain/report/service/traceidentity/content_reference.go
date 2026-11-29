// Package traceidentity owns stable, deployment-neutral Report trace
// selectors shared by the application and persistence boundaries.
package traceidentity

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// ContentReference is the stable opaque selector emitted into Tempo. Raw
// Report persistence identifiers are never used as content locators.
func ContentReference(kind, identity string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(kind) + "\x00" + strings.TrimSpace(identity)))
	return strings.TrimSpace(kind) + ":" + hex.EncodeToString(digest[:])
}
