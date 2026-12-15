// Package canon makes the JSON document that disco stores, hashes and compares for a
// version of a resource, and the paths and the diffs that name parts of it.
//
// The rules are in docs/architecture.md, section "Canonical form, paths and diffs". The
// stored form is what the database keeps. The hash form is the stored form without the
// volatile members and with every list sorted that the collector did not declare
// ordered. A diff is the difference between two hash forms.
package canon
