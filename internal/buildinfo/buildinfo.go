// Package buildinfo holds values set at link time with -ldflags -X, e.g.
//
//	go build -ldflags "-X github.com/shtmthw/scriptcast/internal/buildinfo.Version=v0.1.0" ./cmd/scriptcast
package buildinfo

import "runtime/debug"

var (
	// Version is the release tag; "dev" for local builds.
	Version = "dev"
	// Commit is the git commit. When empty, CommitID falls back to the
	// revision the Go toolchain embeds from the checkout.
	Commit = ""

	// GoogleClientID and GoogleClientSecret are the agency's "Desktop app"
	// OAuth client. Release builds inject them from CI secrets; they are never
	// committed and never printed.
	GoogleClientID     = ""
	GoogleClientSecret = ""
)

// CommitID returns Commit, else the embedded VCS revision (12 characters,
// "-dirty" when the tree had local changes), else "unknown".
func CommitID() string {
	if Commit != "" {
		return Commit
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	var rev string
	var dirty bool
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "unknown"
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if dirty {
		rev += "-dirty"
	}
	return rev
}
