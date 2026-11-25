package tlacheck

// Fingerprints: a 64-bit hash (hashBytes, store.go) of a value's canonical
// encoding (sets normalised, functions in their one form), so equal values
// and equal states have one fingerprint. The store's seen-set keys on them
// as TLC's does, but confirms every match by comparing the encodings, so a
// collision costs a comparison and never merges two states.

const (
	fpPrime1 = 0x9E3779B185EBCA87
	fpPrime2 = 0xC2B2AE3D27D4EB4F
	fpSeed   = 0x27D4EB2F165667C5
)
