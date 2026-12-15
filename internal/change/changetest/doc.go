// Package changetest holds the golden scenarios of the change rules, and plays them
// into any inventory. The rules' own tests play them into the inventory in memory that
// this package holds, and a store's conformance suite plays them into the store, so
// that what a backend stores and reads back gives the same changes.
package changetest
