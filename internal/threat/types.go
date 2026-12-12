// Package threat holds the pure scoring logic. It imports no other project
// package.
package threat

// Space is the security class of a solar system.
type Space string

const (
	Highsec      Space = "highsec"
	Lowsec       Space = "lowsec"
	Nullsec      Space = "nullsec"
	Wormhole     Space = "wormhole"
	UnknownSpace Space = "unknown"
)
