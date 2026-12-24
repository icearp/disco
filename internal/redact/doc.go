// Package redact holds the place for the redaction of secrets, which is not built. The
// core passes each record through a redactor before anything of it is hashed or written,
// and each line of a plugin through it before it is logged. None is the redactor that it
// uses until then, and None replaces nothing.
//
// docs/architecture.md, under "Secret redaction", has the design of the redactor that is
// to take its place.
package redact
