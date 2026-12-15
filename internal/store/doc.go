// Package store holds the Store interface: the inventory as the engine and the app use
// it, in the terms of a scan and its units. It holds no SQL. A backend implements the
// interface in a package of its own, and passes the conformance suite in storetest.
package store
