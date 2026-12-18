package history

import "software.drimotta.dev/br-netcode/src/protocol"

// Slot pairs a stored history value with its simulation tick and a validity
// bit. When T contains no pointers, Slot[T] is pointer-free and incurs zero GC
// scanning overhead.
type Slot[T any] struct {
	Tick  protocol.Tick
	Valid bool
	Value T
}

// RingBuffer stores a fixed-capacity, tick-indexed rolling window of entries
// for a single entity without heap allocations on read or write.
//
// Slots are direct-mapped by tick % capacity so At(tick) executes in O(1) and
// detects both never-written ticks (Valid == false) and overwritten ticks
// (Slot.Tick != tick).
type RingBuffer[T any] struct {
	slots      []Slot[T]
	hasData    bool
	minWritten protocol.Tick
	newest     protocol.Tick
}

// CapacityForDuration returns the ring buffer slot count needed to cover
// durationMs at tickRate Hz using ceiling rounding per docs/POLICY.md so
// storage windows are never shortened. Returns at least 1.
func CapacityForDuration(durationMs, tickRate int) int {
	if durationMs <= 0 || tickRate <= 0 {
		return 1
	}
	slots := (durationMs*tickRate + 999) / 1000
	if slots < 1 {
		return 1
	}
	return slots
}

// NewRingBuffer allocates a fixed-size RingBuffer with the given positive
// capacity. It panics if capacity <= 0.
func NewRingBuffer[T any](capacity int) *RingBuffer[T] {
	if capacity <= 0 {
		panic("history: ring buffer capacity must be positive")
	}
	return &RingBuffer[T]{
		slots: make([]Slot[T], capacity),
	}
}

// Cap returns the fixed number of tick slots retained by r.
func (r *RingBuffer[T]) Cap() int {
	return len(r.slots)
}

// Write stores value at the slot corresponding to tick, overwriting any older
// entry occupying tick % Cap().
func (r *RingBuffer[T]) Write(tick protocol.Tick, value T) {
	idx := int(uint64(tick) % uint64(len(r.slots)))
	r.slots[idx] = Slot[T]{
		Tick:  tick,
		Valid: true,
		Value: value,
	}
	if !r.hasData {
		r.hasData = true
		r.minWritten = tick
		r.newest = tick
		return
	}
	if tick < r.minWritten {
		r.minWritten = tick
	}
	if tick > r.newest {
		r.newest = tick
	}
}

// At returns the value stored for tick and true if that slot is currently valid
// and matches tick. Missing or overwritten ticks return the zero value and false.
func (r *RingBuffer[T]) At(tick protocol.Tick) (T, bool) {
	var zero T
	if !r.hasData {
		return zero, false
	}
	idx := int(uint64(tick) % uint64(len(r.slots)))
	slot := r.slots[idx]
	if !slot.Valid || slot.Tick != tick {
		return zero, false
	}
	return slot.Value, true
}

// Latest returns the slot with the highest tick written to r, or false if empty.
func (r *RingBuffer[T]) Latest() (Slot[T], bool) {
	var zero Slot[T]
	if !r.hasData {
		return zero, false
	}
	idx := int(uint64(r.newest) % uint64(len(r.slots)))
	slot := r.slots[idx]
	if !slot.Valid || slot.Tick != r.newest {
		return zero, false
	}
	return slot, true
}

// Range returns up to two contiguous slices referencing the backing array of r
// covering all retained ticks in the inclusive range [from, to] in chronological
// order, with zero heap allocations.
//
// Because slots are returned directly from the backing array, callers must not
// retain the slices across future Write calls that could wrap around into them.
// If interior ticks were skipped, those slots appear in-place with Valid == false
// (or a non-matching Tick).
func (r *RingBuffer[T]) Range(from, to protocol.Tick) (first, second []Slot[T]) {
	if !r.hasData || from > to {
		return nil, nil
	}

	// Perform bounds arithmetic in uint64 to eliminate uint32 wrap/underflow
	// edge cases when ticks are near 0 or MaxUint32.
	lo := uint64(from)
	hi := uint64(to)
	cap64 := uint64(len(r.slots))

	if hi > uint64(r.newest) {
		hi = uint64(r.newest)
	}
	if lo < uint64(r.minWritten) {
		lo = uint64(r.minWritten)
	}
	if lo > hi {
		return nil, nil
	}

	// A ring buffer of capacity N can hold at most N distinct ticks up to hi.
	if hi-lo+1 > cap64 {
		lo = hi - cap64 + 1
	}

	// Trim overwritten or unwritten leading slots so first[0] is guaranteed valid.
	for lo <= hi {
		s := r.slots[int(lo%cap64)]
		if s.Valid && uint64(s.Tick) == lo {
			break
		}
		lo++
	}
	if lo > hi {
		return nil, nil
	}

	// Trim unwritten trailing slots so the final slot is guaranteed valid.
	for hi >= lo {
		s := r.slots[int(hi%cap64)]
		if s.Valid && uint64(s.Tick) == hi {
			break
		}
		if hi == 0 {
			return nil, nil
		}
		hi--
	}
	if lo > hi {
		return nil, nil
	}

	startIdx := int(lo % cap64)
	endIdx := int(hi % cap64)
	if startIdx <= endIdx {
		return r.slots[startIdx : endIdx+1], nil
	}
	// Wraparound: tail of backing slice followed by head up through endIdx.
	return r.slots[startIdx:], r.slots[:endIdx+1]
}
