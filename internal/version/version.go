package version

import "time"

var (
	// Version, Commit, and BuildTime are injected at build time via -ldflags.
	Version   = "dev"
	Commit    = ""
	BuildTime = ""
	Repo      = "mynora-dot/shiphub"
	StartedAt = time.Now().UTC()
)
