package diff

// Unified renders a unified diff of old and new, or "" when they are the
// same.
func Unified(oldName, newName string, old, new []byte) string {
	return Compute(oldName, newName, old, new).Unified()
}
