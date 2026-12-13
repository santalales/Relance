//go:build !localsqlite

package main

// The default build uses modernc.org/sqlite: pure Go, no cgo, so the binary
// cross-compiles to any server (amd64 or arm64) with no C toolchain.
import _ "modernc.org/sqlite"

const sqliteDriverName = "sqlite"
