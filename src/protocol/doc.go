// Package protocol defines the value-typed simulation state, client input
// commands, snapshot structures, and fixed-point/quantized wire codecs shared
// across the server, predictor, reconciler, and client implementations.
//
// All hot-path data types in this package intentionally avoid pointers, slices,
// and interfaces so they stay allocation-free and avoid Go garbage-collector
// scanning overhead.
package protocol
