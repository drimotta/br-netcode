package history

import (
	"reflect"
	"testing"

	"software.drimotta.dev/br-netcode/src/protocol"
)

func TestSlotIsPointerFreeForPlayerState(t *testing.T) {
	typ := reflect.TypeOf(Slot[protocol.PlayerState]{})
	var walk func(reflect.Type)
	walk = func(rt reflect.Type) {
		switch rt.Kind() {
		case reflect.Bool,
			reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
			reflect.Float32, reflect.Float64:
			return
		case reflect.Array:
			walk(rt.Elem())
		case reflect.Struct:
			for i := range rt.NumField() {
				walk(rt.Field(i).Type)
			}
		default:
			t.Fatalf("Slot[PlayerState] contains non-value kind %s (%s)", rt.Kind(), rt)
		}
	}
	walk(typ)
}

func TestCapacityForDuration(t *testing.T) {
	cases := []struct {
		durationMs int
		tickRate   int
		want       int
	}{
		{3000, 20, 60},
		{3000, 30, 90},
		{3000, 60, 180},
		{500, 30, 15},
		{100, 30, 3},
		{101, 30, 4}, // ceiling rounding preserves buffer window
	}
	for _, tc := range cases {
		if got := CapacityForDuration(tc.durationMs, tc.tickRate); got != tc.want {
			t.Errorf("CapacityForDuration(%d, %d) = %d, want %d", tc.durationMs, tc.tickRate, got, tc.want)
		}
	}
}

func TestRingBufferAtDistinguishesValidMissingAndOverwritten(t *testing.T) {
	rb := NewRingBuffer[protocol.PlayerState](10)

	// Missing before any writes (including tick 0).
	if _, ok := rb.At(0); ok {
		t.Fatalf("expected tick 0 to be missing in empty buffer")
	}
	if _, ok := rb.Latest(); ok {
		t.Fatalf("expected Latest to be false in empty buffer")
	}

	// Write ticks 0..14 (capacity 10 -> 0..4 overwritten by 10..14).
	for tick := protocol.Tick(0); tick < 15; tick++ {
		rb.Write(tick, protocol.PlayerState{
			Pos: protocol.Vec3{X: float32(tick), Y: 0, Z: 0},
		})
	}

	for tick := protocol.Tick(0); tick < 5; tick++ {
		if _, ok := rb.At(tick); ok {
			t.Fatalf("expected overwritten tick %d to return ok=false", tick)
		}
	}
	for tick := protocol.Tick(5); tick < 15; tick++ {
		got, ok := rb.At(tick)
		if !ok {
			t.Fatalf("expected live tick %d to return ok=true", tick)
		}
		if got.Pos.X != float32(tick) {
			t.Fatalf("tick %d Pos.X = %v, want %v", tick, got.Pos.X, float32(tick))
		}
	}
	if _, ok := rb.At(15); ok {
		t.Fatalf("expected unwritten future tick 15 to return ok=false")
	}

	latest, ok := rb.Latest()
	if !ok || latest.Tick != 14 || latest.Value.Pos.X != 14 {
		t.Fatalf("Latest() = (%+v, %v), want tick 14", latest, ok)
	}
}

func TestRingBufferRangeContiguousWraparoundAndClamping(t *testing.T) {
	rb := NewRingBuffer[int](10)

	// Empty buffer returns nil, nil.
	if a, b := rb.Range(0, 5); a != nil || b != nil {
		t.Fatalf("empty Range = (%v, %v), want (nil, nil)", a, b)
	}

	// Write ticks 1..15 (slots hold 6..15: indices 6..9 hold 6..9, indices 0..5 hold 10..15).
	for tick := protocol.Tick(1); tick <= 15; tick++ {
		rb.Write(tick, int(tick*10))
	}

	collect := func(a, b []Slot[int]) []protocol.Tick {
		var out []protocol.Tick
		for _, s := range a {
			if s.Valid {
				out = append(out, s.Tick)
			}
		}
		for _, s := range b {
			if s.Valid {
				out = append(out, s.Tick)
			}
		}
		return out
	}

	cases := []struct {
		name      string
		from, to  protocol.Tick
		wantTicks []protocol.Tick
		wantTwo   bool
	}{
		{
			name:      "contiguous before wrap",
			from:      6,
			to:        9,
			wantTicks: []protocol.Tick{6, 7, 8, 9},
			wantTwo:   false,
		},
		{
			name:      "contiguous after wrap",
			from:      11,
			to:        14,
			wantTicks: []protocol.Tick{11, 12, 13, 14},
			wantTwo:   false,
		},
		{
			name:      "wraparound across boundary",
			from:      8,
			to:        12,
			wantTicks: []protocol.Tick{8, 9, 10, 11, 12},
			wantTwo:   true,
		},
		{
			name:      "full capacity wraparound",
			from:      6,
			to:        15,
			wantTicks: []protocol.Tick{6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
			wantTwo:   true,
		},
		{
			name:      "partially overwritten start trimmed cleanly",
			from:      2,
			to:        12,
			wantTicks: []protocol.Tick{6, 7, 8, 9, 10, 11, 12},
			wantTwo:   true,
		},
		{
			name:      "partially future end trimmed cleanly",
			from:      12,
			to:        25,
			wantTicks: []protocol.Tick{12, 13, 14, 15},
			wantTwo:   false,
		},
		{
			name:      "entirely overwritten returns empty",
			from:      1,
			to:        5,
			wantTicks: nil,
			wantTwo:   false,
		},
		{
			name:      "inverted range returns empty",
			from:      12,
			to:        8,
			wantTicks: nil,
			wantTwo:   false,
		},
		{
			name:      "single tick",
			from:      10,
			to:        10,
			wantTicks: []protocol.Tick{10},
			wantTwo:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first, second := rb.Range(tc.from, tc.to)
			if tc.wantTwo && len(second) == 0 {
				t.Fatalf("expected two slices on wraparound, got len(first)=%d, len(second)=0", len(first))
			}
			if !tc.wantTwo && len(second) != 0 {
				t.Fatalf("expected single slice, got len(second)=%d", len(second))
			}
			got := collect(first, second)
			if !reflect.DeepEqual(got, tc.wantTicks) {
				t.Fatalf("ticks = %v, want %v", got, tc.wantTicks)
			}
		})
	}
}

func TestRingBufferRangeWithInteriorGap(t *testing.T) {
	rb := NewRingBuffer[int](10)
	rb.Write(5, 50)
	// Skip tick 6 intentionally.
	rb.Write(7, 70)
	rb.Write(8, 80)

	first, second := rb.Range(4, 9)
	if second != nil {
		t.Fatalf("expected single slice, got second=%v", second)
	}
	if len(first) != 4 {
		t.Fatalf("len(first) = %d, want 4 (ticks 5, gap 6, 7, 8)", len(first))
	}
	if !first[0].Valid || first[0].Tick != 5 {
		t.Errorf("slot 0 = %+v, want valid tick 5", first[0])
	}
	if first[1].Valid {
		t.Errorf("slot 1 = %+v, want invalid gap for tick 6", first[1])
	}
	if !first[2].Valid || first[2].Tick != 7 {
		t.Errorf("slot 2 = %+v, want valid tick 7", first[2])
	}
	if !first[3].Valid || first[3].Tick != 8 {
		t.Errorf("slot 3 = %+v, want valid tick 8", first[3])
	}
}

func BenchmarkRingBufferAtAndRangeZeroAllocs(b *testing.B) {
	rb := NewRingBuffer[protocol.PlayerState](CapacityForDuration(3000, 30))
	for tick := protocol.Tick(0); tick < 200; tick++ {
		rb.Write(tick, protocol.PlayerState{Pos: protocol.Vec3{X: float32(tick)}})
	}

	b.ReportAllocs()
	for b.Loop() {
		_, _ = rb.At(185)
		s1, s2 := rb.Range(150, 195)
		if len(s1)+len(s2) == 0 {
			b.Fatal("unexpected empty range")
		}
	}
}
