package secretstore

import "strings"

// BlockAssociatedData returns the canonical v3 associated-data bytes for a
// block's metadata. The tvault integration uses the same canonical encoding so
// config blocks sealed offline/with the CLI decrypt server-side unchanged.
func BlockAssociatedData(ref, owner, scope, label, keyRef, location string) []byte {
	return []byte(strings.Join([]string{
		"tvault-block:v3",
		strings.TrimSpace(ref),
		strings.TrimSpace(owner),
		strings.TrimSpace(scope),
		strings.TrimSpace(label),
		strings.TrimSpace(keyRef),
		strings.TrimSpace(location),
	}, "\n"))
}

// AssociatedData returns the canonical v3 associated data for b.
func (b Block) AssociatedData() []byte {
	return BlockAssociatedData(b.Ref, b.OwnerUUID, b.Scope, b.Label, b.KeyRef, b.Location)
}
