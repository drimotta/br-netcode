// Package sim implements the deterministic, pure movement step function
// Step(state, input, dt, world), the axis-aligned bounding-box (AABB) toy world,
// and the fixed-timestep server tick loop.
//
// Separation of concerns: sim accepts narrow consumer-defined interfaces for
// ingress, late-input reconciliation, stall prediction, area-of-interest
// filtering, and egress so higher-layer packages (predict, reconcile, netsim,
// transport) can depend on sim without introducing import cycles.
package sim
