// Package file forwards the fari/file/v1 canonical, signed, and encrypted
// file formats (.fari, .farib, .faris, .farix) to the standalone sibling
// module github.com/WillBeebe/fari/file.
//
// Existing callers in github.com/WillBeebe/fari/wire and downstream modules
// retain identical Go types (via type aliases), error sentinels, and function
// signatures while new standalone consumers can import
// github.com/WillBeebe/fari/file directly without coupling to fari/wire.
package file
