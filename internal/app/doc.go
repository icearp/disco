// Package app holds the use cases of disco, shared by the command line and the TUI.
//
// It is the only package the two front ends call. Neither front end holds SQL or talks
// to a plugin: a use case here reaches the store, the engine and the plugin host for
// them. The design is docs/architecture.md, section "System shape".
package app
