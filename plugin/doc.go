// Package plugin is the contract between the disco core and a provider plugin.
//
// A provider plugin is a separate executable that lists the resources of one service
// provider. It imports this module and nothing else from disco. The module depends on
// the standard library only, which keeps every plugin's executable small.
//
// The design is docs/architecture.md in the core's repository. Its section "Provider
// contract" gives the types and the wire protocol.
package plugin
