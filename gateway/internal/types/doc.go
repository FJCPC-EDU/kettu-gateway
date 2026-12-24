// Package types holds every data structure and interface the gateway's packages share.
//
// It is the single place where a shape is declared, so packages written in parallel agree on it
// without importing each other. The wire formats these types marshal to are specified in
// docs/contracts/config-schema.json and docs/contracts/rpc-protocol.md; where the two disagree,
// the documents are the contract and this package is the bug.
//
// Files:
//
//	types.go      configuration: Config, Upstream, Account, RouteGroup, GatewayKey and their parts
//	messages.go   the protocol-neutral model request and answer
//	rpc.go        JSON-RPC frames, errors, events and every method's result
//	interfaces.go the seams between packages
package types
