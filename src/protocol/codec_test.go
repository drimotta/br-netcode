package protocol

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

// assertPointerFree recursively verifies that typ contains no pointers, slices,
// maps, channels, funcs, strings, or interfaces so GC never has to scan it.
func assertPointerFree(t *testing.T, typ reflect.Type) {
	t.Helper()
	switch typ.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128:
		return
	case reflect.Array:
		assertPointerFree(t, typ.Elem())
	case reflect.Struct:
		for i := range typ.NumField() {
			assertPointerFree(t, typ.Field(i).Type)
		}
	default:
		t.Fatalf("type %s contains non-value kind %s", typ, typ.Kind())
	}
}

func TestHotPathTypesArePointerFree(t *testing.T) {
	assertPointerFree(t, reflect.TypeOf(Vec3{}))
	assertPointerFree(t, reflect.TypeOf(PlayerState{}))
	assertPointerFree(t, reflect.TypeOf(InputCmd{}))
	assertPointerFree(t, reflect.TypeOf(EntitySnapshot{}))
	assertPointerFree(t, reflect.TypeOf(CorrectionHint{}))
}

func TestPlayerStateCodecRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		state PlayerState
	}{
		{
			name: "zero state",
			state: PlayerState{
				Grounded: false,
				Stance:   StanceStanding,
			},
		},
		{
			name: "running positive coordinates",
			state: PlayerState{
				Pos:      Vec3{X: 123.456, Y: 1.750, Z: -987.654},
				Vel:      Vec3{X: 4.5, Y: 0.0, Z: -3.25},
				Yaw:      1.2345,
				Pitch:    -0.5,
				Grounded: true,
				Stance:   StanceStanding,
			},
		},
		{
			name: "crouching falling negative yaw",
			state: PlayerState{
				Pos:      Vec3{X: -4000.123, Y: 42.999, Z: 3999.876},
				Vel:      Vec3{X: -6.5, Y: -39.5, Z: 2.5},
				Yaw:      -2.85,
				Pitch:    1.45,
				Grounded: false,
				Stance:   StanceCrouching,
			},
		},
		{
			name: "prone extreme pitch",
			state: PlayerState{
				Pos:      Vec3{X: 0.001, Y: 0.0, Z: -0.001},
				Vel:      Vec3{X: 0, Y: 0, Z: 0},
				Yaw:      -math.Pi,
				Pitch:    math.Pi / 2,
				Grounded: true,
				Stance:   StanceProne,
			},
		},
	}

	var buf [PlayerStateWireSize]byte
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, err := EncodePlayerState(buf[:], tc.state)
			if err != nil {
				t.Fatalf("EncodePlayerState failed: %v", err)
			}
			if n != PlayerStateWireSize {
				t.Fatalf("encoded size = %d, want %d", n, PlayerStateWireSize)
			}

			got, m, err := DecodePlayerState(buf[:])
			if err != nil {
				t.Fatalf("DecodePlayerState failed: %v", err)
			}
			if m != PlayerStateWireSize {
				t.Fatalf("decoded size = %d, want %d", m, PlayerStateWireSize)
			}

			const posTol = 0.0015   // <= 1.5 mm
			const velTol = 0.003    // <= 3 mm/s
			const angleTol = 0.0005 // <= 0.03 deg

			assertNear(t, "Pos.X", got.Pos.X, tc.state.Pos.X, posTol)
			assertNear(t, "Pos.Y", got.Pos.Y, tc.state.Pos.Y, posTol)
			assertNear(t, "Pos.Z", got.Pos.Z, tc.state.Pos.Z, posTol)
			assertNear(t, "Vel.X", got.Vel.X, tc.state.Vel.X, velTol)
			assertNear(t, "Vel.Y", got.Vel.Y, tc.state.Vel.Y, velTol)
			assertNear(t, "Vel.Z", got.Vel.Z, tc.state.Vel.Z, velTol)
			assertAngleNear(t, "Yaw", got.Yaw, tc.state.Yaw, angleTol)
			assertNear(t, "Pitch", got.Pitch, tc.state.Pitch, angleTol)
			if got.Grounded != tc.state.Grounded {
				t.Errorf("Grounded = %v, want %v", got.Grounded, tc.state.Grounded)
			}
			if got.Stance != tc.state.Stance {
				t.Errorf("Stance = %v, want %v", got.Stance, tc.state.Stance)
			}
		})
	}
}

func TestPlayerStateCodecBufferTooShort(t *testing.T) {
	short := make([]byte, PlayerStateWireSize-1)
	if _, err := EncodePlayerState(short, PlayerState{}); !errors.Is(err, ErrBufferTooShort) {
		t.Fatalf("EncodePlayerState short err = %v, want ErrBufferTooShort", err)
	}
	if _, _, err := DecodePlayerState(short); !errors.Is(err, ErrBufferTooShort) {
		t.Fatalf("DecodePlayerState short err = %v, want ErrBufferTooShort", err)
	}
}

func TestPlayerStateCodecInvalidStance(t *testing.T) {
	var buf [PlayerStateWireSize]byte
	if _, err := EncodePlayerState(buf[:], PlayerState{Stance: Stance(99)}); !errors.Is(err, ErrInvalidStance) {
		t.Fatalf("EncodePlayerState invalid stance err = %v, want ErrInvalidStance", err)
	}
	// Manually corrupt stance bits in flags byte (last byte) to value 3 (unused).
	buf[PlayerStateWireSize-1] = 0x06
	if _, _, err := DecodePlayerState(buf[:]); !errors.Is(err, ErrInvalidStance) {
		t.Fatalf("DecodePlayerState invalid stance err = %v, want ErrInvalidStance", err)
	}
}

func TestInputCmdCodecRoundTripAndClamping(t *testing.T) {
	cmd := InputCmd{
		ClientTick: 4242,
		MoveX:      -0.75,
		MoveZ:      1.0,
		Yaw:        2.25,
		Pitch:      -1.1,
		Buttons:    ButtonJump | ButtonSprint | ButtonFire,
	}

	var buf [InputCmdWireSize]byte
	n, err := EncodeInputCmd(buf[:], cmd)
	if err != nil {
		t.Fatalf("EncodeInputCmd failed: %v", err)
	}
	if n != InputCmdWireSize {
		t.Fatalf("encoded size = %d, want %d", n, InputCmdWireSize)
	}

	got, m, err := DecodeInputCmd(buf[:])
	if err != nil {
		t.Fatalf("DecodeInputCmd failed: %v", err)
	}
	if m != InputCmdWireSize {
		t.Fatalf("decoded size = %d, want %d", m, InputCmdWireSize)
	}

	if got.ClientTick != cmd.ClientTick {
		t.Errorf("ClientTick = %d, want %d", got.ClientTick, cmd.ClientTick)
	}
	assertNear(t, "MoveX", got.MoveX, cmd.MoveX, 0.01)
	assertNear(t, "MoveZ", got.MoveZ, cmd.MoveZ, 0.01)
	assertAngleNear(t, "Yaw", got.Yaw, cmd.Yaw, 0.0005)
	assertNear(t, "Pitch", got.Pitch, cmd.Pitch, 0.0005)
	if got.Buttons != cmd.Buttons {
		t.Errorf("Buttons = %b, want %b", got.Buttons, cmd.Buttons)
	}

	// Out-of-range axes must clamp cleanly to [-1, 1].
	clampedIn := InputCmd{MoveX: 5.0, MoveZ: -9.0, Pitch: 10.0}
	if _, err := EncodeInputCmd(buf[:], clampedIn); err != nil {
		t.Fatalf("EncodeInputCmd clamped failed: %v", err)
	}
	clampedOut, _, err := DecodeInputCmd(buf[:])
	if err != nil {
		t.Fatalf("DecodeInputCmd clamped failed: %v", err)
	}
	assertNear(t, "clamped MoveX", clampedOut.MoveX, 1.0, 0.001)
	assertNear(t, "clamped MoveZ", clampedOut.MoveZ, -1.0, 0.001)
	assertNear(t, "clamped Pitch", clampedOut.Pitch, math.Pi/2, 0.001)
}

func TestInputCmdCodecBufferTooShort(t *testing.T) {
	short := make([]byte, InputCmdWireSize-1)
	if _, err := EncodeInputCmd(short, InputCmd{}); !errors.Is(err, ErrBufferTooShort) {
		t.Fatalf("EncodeInputCmd short err = %v, want ErrBufferTooShort", err)
	}
	if _, _, err := DecodeInputCmd(short); !errors.Is(err, ErrBufferTooShort) {
		t.Fatalf("DecodeInputCmd short err = %v, want ErrBufferTooShort", err)
	}
}

func TestQuantizeInputIsIdempotent(t *testing.T) {
	raw := InputCmd{
		ClientTick: 100,
		MoveX:      0.333333,
		MoveZ:      -0.666667,
		Yaw:        4.5, // outside [-pi, pi), must wrap
		Pitch:      0.42,
		Buttons:    ButtonCrouch,
	}
	q1 := QuantizeInput(raw)
	q2 := QuantizeInput(q1)
	if q1 != q2 {
		t.Fatalf("QuantizeInput is not idempotent: q1=%+v, q2=%+v", q1, q2)
	}
	if q1.Yaw < -math.Pi || q1.Yaw >= math.Pi {
		t.Fatalf("Quantized Yaw %v out of [-pi, pi)", q1.Yaw)
	}
}

func TestEntitySnapshotCodecRoundTrip(t *testing.T) {
	in := EntitySnapshot{
		PlayerID: 77,
		State: PlayerState{
			Pos:      Vec3{X: 12.5, Y: 0.0, Z: -8.25},
			Vel:      Vec3{X: 1.5, Y: 0.0, Z: 2.0},
			Yaw:      0.75,
			Pitch:    -0.2,
			Grounded: true,
			Stance:   StanceStanding,
		},
		Predicted:  true,
		Stale:      false,
		Confidence: 0.65,
	}

	var buf [EntitySnapshotWireSize]byte
	n, err := EncodeEntitySnapshot(buf[:], in)
	if err != nil {
		t.Fatalf("EncodeEntitySnapshot failed: %v", err)
	}
	if n != EntitySnapshotWireSize {
		t.Fatalf("encoded size = %d, want %d", n, EntitySnapshotWireSize)
	}

	got, m, err := DecodeEntitySnapshot(buf[:])
	if err != nil {
		t.Fatalf("DecodeEntitySnapshot failed: %v", err)
	}
	if m != EntitySnapshotWireSize {
		t.Fatalf("decoded size = %d, want %d", m, EntitySnapshotWireSize)
	}
	if got.PlayerID != in.PlayerID || got.Predicted != in.Predicted || got.Stale != in.Stale {
		t.Fatalf("metadata mismatch: got %+v, want %+v", got, in)
	}
	assertNear(t, "Confidence", got.Confidence, in.Confidence, 1.0/255.0)
}

func BenchmarkCodecZeroAllocs(b *testing.B) {
	var stateBuf [PlayerStateWireSize]byte
	var inputBuf [InputCmdWireSize]byte
	state := PlayerState{Pos: Vec3{10, 2, -5}, Vel: Vec3{3, 0, 1}, Yaw: 1.0, Grounded: true}
	cmd := InputCmd{ClientTick: 99, MoveX: 0.5, MoveZ: 1.0, Yaw: 1.0, Buttons: ButtonSprint}

	b.ReportAllocs()
	for b.Loop() {
		_, _ = EncodePlayerState(stateBuf[:], state)
		_, _, _ = DecodePlayerState(stateBuf[:])
		_, _ = EncodeInputCmd(inputBuf[:], cmd)
		_, _, _ = DecodeInputCmd(inputBuf[:])
	}
}

func assertNear(t *testing.T, label string, got, want, tol float32) {
	t.Helper()
	if diff := float32(math.Abs(float64(got - want))); diff > tol {
		t.Errorf("%s = %v, want %v (diff %v > tol %v)", label, got, want, diff, tol)
	}
}

func assertAngleNear(t *testing.T, label string, got, want, tol float32) {
	t.Helper()
	diff := math.Mod(float64(got-want)+math.Pi, 2*math.Pi)
	if diff < 0 {
		diff += 2 * math.Pi
	}
	diff -= math.Pi
	if math.Abs(diff) > float64(tol) {
		t.Errorf("%s = %v, want %v (angular diff %v > tol %v)", label, got, want, diff, tol)
	}
}
