// Package v1 is the public, versioned SDK for mterm runtime plugins.
//
// Runtime plugins are independent executables supervised by mterm. They must
// never be linked into the main application, import mterm/internal packages, or
// use Go's compile-time plugin loader. This package contains only protocol DTOs,
// stable method names and bounded newline-delimited JSON-RPC helpers so it can
// be imported by third-party modules without pulling in mterm internals.
//
// A plugin process writes one UTF-8 JSON value per line to stdout and accepts
// the same framing on stdin. The host sends plugin.initialize first and expects
// an InitializeResult matching the Manifest identity, API version and declared
// entries; stdout is reserved for protocol frames, while stderr is captured as
// bounded, redacted diagnostic logs. UI actions travel as UIRequest/UIResponse
// values, and production plugins declare one of the update contracts in the
// Manifest (https-json, github-release, plugin-callback or local-directory).
//
// Additive fields may be introduced within v1 when older hosts and plugins can
// safely ignore them. Removing a field, changing semantics or changing the wire
// framing requires a new major API version such as mterm.plugin/v2.
package v1
