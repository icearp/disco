// Package change holds the change rules of the design's section "Scan and change
// semantics": given what a finished scan unit sent and what the inventory holds, it
// says which resources are new, modified, replaced, renamed, moved or gone.
//
// The rules read the inventory and hand back their steps through the Inventory
// interface. The package holds no SQL and no scheduling: a store implements the
// interface, and the engine decides when a unit is finished.
package change
