// Package cacheprefix defines the internal comparison codes shared by the
// runtime, tunnel, usage ledger and operator API. Positive values identify
// the first changed message (one-based). Zero means diagnostics were absent.
package cacheprefix

const (
	Cold        = -1
	Same        = -2
	Appended    = -3
	System      = -4
	Tools       = -5
	MaxMessages = 2048
)

func Valid(code int32) bool { return code >= Tools && code <= MaxMessages }
