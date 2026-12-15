// Package engine runs scan units: it reads a unit's records from a provider's session,
// puts each in stored form, stages it in the store, and ends the unit with the outcome
// that the design's table of unit outcomes gives. The design is docs/architecture.md,
// sections "Scan and change semantics" and "Operations".
package engine
