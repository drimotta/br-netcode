// Package history provides a fixed-size, tick-tagged ring buffer for storing
// per-player historical states without heap allocations on read or write.
//
// Each slot records its simulation tick so At(tick) distinguishes valid entries
// from overwritten or never-written ticks, and Range(from, to) returns up to
// two contiguous slices across wraparound boundaries with zero allocations.
package history
