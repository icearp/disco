// Package redact finds the secrets in what a provider returned, so that the core can
// replace them before anything is hashed or written.
//
// The scanner is Betterleaks, linked as a library and run with the rules it ships.
// docs/architecture.md, under "Change detection rules", says why, and what was measured.
package redact
