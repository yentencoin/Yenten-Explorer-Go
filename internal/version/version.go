// Package version holds the single source of truth for the application version.
// Bump it on every notable change; the binary, P2P user agent and release
// artifact names all derive from it.
package version

// Version is the semantic version of Yenten Explorer.
const Version = "1.2.4"

// UserAgent is the P2P subversion string sent to peers.
const UserAgent = "/YentenExplorer:" + Version + "/"
