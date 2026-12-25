// Package idgen generates opaque identifiers for domain entities.
package idgen

import "github.com/google/uuid"

// UUIDv7 generates time-ordered UUIDv7 identifiers with an optional prefix.
type UUIDv7 struct{}

// NewID returns prefix_<uuidv7> when prefix is not empty, or the UUID alone.
func (UUIDv7) NewID(prefix string) string {
	id := uuid.Must(uuid.NewV7()).String()
	if prefix == "" {
		return id
	}
	return prefix + "_" + id
}
