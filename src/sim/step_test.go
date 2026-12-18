package sim

import (
	"math"
	"testing"

	"software.drimotta.dev/br-netcode/src/protocol"
)

func TestStepDeterminismAcrossTickRates(t *testing.T) {
	world := NewToyWorld()
	start := protocol.PlayerState{
		Pos:      protocol.Vec3{X: -5, Y: 0, Z: -5},
		Grounded: true,
		Stance:   protocol.StanceStanding,
	}

	for _, hz := range []int{20, 30, 60} {
		dt := float32(1.0) / float32(hz)
		run := func() protocol.PlayerState {
			s := start
			for tick := range 120 {
				cmd := protocol.QuantizeInput(protocol.InputCmd{
					ClientTick: protocol.Tick(tick),
					MoveX:      float32(math.Sin(float64(tick) * 0.1)),
					MoveZ:      1.0,
					Yaw:        float32(tick) * 0.05,
					Buttons:    protocol.ButtonSprint,
				})
				s = Step(s, cmd, dt, world)
			}
			return s
		}

		a := run()
		b := run()
		if a != b {
			t.Fatalf("%d Hz non-deterministic: run1=%+v, run2=%+v", hz, a, b)
		}
	}
}

func TestStepAccelerationFrictionAndSpeedCaps(t *testing.T) {
	cfg := DefaultMoveConfig()
	dt := float32(1.0 / 30.0)

	cases := []struct {
		name       string
		cmd        protocol.InputCmd
		wantSpeed  float32
		wantStance protocol.Stance
	}{
		{
			name:       "walk forward",
			cmd:        protocol.InputCmd{MoveZ: 1.0},
			wantSpeed:  cfg.WalkSpeed,
			wantStance: protocol.StanceStanding,
		},
		{
			name:       "diagonal walk normalized",
			cmd:        protocol.InputCmd{MoveX: 1.0, MoveZ: 1.0},
			wantSpeed:  cfg.WalkSpeed,
			wantStance: protocol.StanceStanding,
		},
		{
			name:       "sprint forward",
			cmd:        protocol.InputCmd{MoveZ: 1.0, Buttons: protocol.ButtonSprint},
			wantSpeed:  cfg.SprintSpeed,
			wantStance: protocol.StanceStanding,
		},
		{
			name:       "crouch ignores sprint",
			cmd:        protocol.InputCmd{MoveZ: 1.0, Buttons: protocol.ButtonCrouch | protocol.ButtonSprint},
			wantSpeed:  cfg.CrouchSpeed,
			wantStance: protocol.StanceCrouching,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := protocol.PlayerState{Grounded: true, Stance: protocol.StanceStanding}
			for range 60 {
				s = Step(s, tc.cmd, dt, nil)
			}
			speed := float32(math.Hypot(float64(s.Vel.X), float64(s.Vel.Z)))
			if math.Abs(float64(speed-tc.wantSpeed)) > 0.05 {
				t.Fatalf("horizontal speed = %v, want %v", speed, tc.wantSpeed)
			}
			if s.Stance != tc.wantStance {
				t.Fatalf("stance = %v, want %v", s.Stance, tc.wantStance)
			}

			// Releasing input must decelerate smoothly via friction to a full stop.
			idle := protocol.InputCmd{Buttons: tc.cmd.Buttons & protocol.ButtonCrouch}
			for range 30 {
				s = Step(s, idle, dt, nil)
			}
			stoppedSpeed := float32(math.Hypot(float64(s.Vel.X), float64(s.Vel.Z)))
			if stoppedSpeed != 0 {
				t.Fatalf("expected full stop after friction, got speed %v", stoppedSpeed)
			}
		})
	}
}

func TestStepJumpAndGravityArc(t *testing.T) {
	dt := float32(1.0 / 30.0)
	s := protocol.PlayerState{Grounded: true, Stance: protocol.StanceStanding}

	// Trigger jump on tick 0.
	s = Step(s, protocol.InputCmd{Buttons: protocol.ButtonJump}, dt, nil)
	if s.Grounded {
		t.Fatalf("expected airborne after jump")
	}
	if s.Pos.Y <= 0 {
		t.Fatalf("expected upward displacement after jump, got Y=%v", s.Pos.Y)
	}

	maxY := s.Pos.Y
	landed := false
	for range 60 {
		s = Step(s, protocol.InputCmd{}, dt, nil)
		if s.Pos.Y > maxY {
			maxY = s.Pos.Y
		}
		if s.Grounded {
			landed = true
			break
		}
	}

	if !landed {
		t.Fatalf("player never landed back on floor; final state=%+v", s)
	}
	if maxY < 0.7 {
		t.Fatalf("jump apex too low: %v m", maxY)
	}
	if s.Pos.Y != 0 || s.Vel.Y != 0 {
		t.Fatalf("expected clean landing at Y=0, Vel.Y=0; got Pos.Y=%v, Vel.Y=%v", s.Pos.Y, s.Vel.Y)
	}
}

func TestStepWallCollisionAndSliding(t *testing.T) {
	world := &World{
		FloorY: 0,
		Config: DefaultMoveConfig(),
		Boxes: []AABB{
			{Min: protocol.Vec3{X: 2, Y: 0, Z: -5}, Max: protocol.Vec3{X: 3, Y: 3, Z: 5}},
		},
	}

	dt := float32(1.0 / 30.0)
	s := protocol.PlayerState{
		Pos:      protocol.Vec3{X: 0, Y: 0, Z: 0},
		Grounded: true,
	}

	// Run diagonally (+X into wall, +Z along wall).
	cmd := protocol.InputCmd{MoveX: 1.0, MoveZ: 1.0, Buttons: protocol.ButtonSprint}
	for range 60 {
		s = Step(s, cmd, dt, world)
		if world.Collides(world.PlayerAABB(s.Pos, s.Stance)) {
			t.Fatalf("player penetrated wall: Pos=%+v", s.Pos)
		}
	}

	maxAllowedX := 2.0 - world.Config.PlayerHalfWidth
	if s.Pos.X > maxAllowedX+0.001 {
		t.Fatalf("player passed through wall: X=%v > max %v", s.Pos.X, maxAllowedX)
	}
	if s.Pos.Z < 3.0 {
		t.Fatalf("player failed to slide along wall: Z=%v", s.Pos.Z)
	}
}

func TestStepToyWorldCornerGrazingAndCover(t *testing.T) {
	world := NewToyWorld()
	if len(world.Boxes) < 8 {
		t.Fatalf("expected toy world with perimeter + interior obstacles, got %d boxes", len(world.Boxes))
	}

	dt := float32(1.0 / 30.0)

	// Walk diagonally into the central L-wall outer corner and verify zero penetration.
	s := protocol.PlayerState{
		Pos:      protocol.Vec3{X: -3.0, Y: 0, Z: -3.0},
		Grounded: true,
	}
	cmd := protocol.InputCmd{MoveX: 1.0, MoveZ: 1.0, Buttons: protocol.ButtonSprint}
	for tick := range 120 {
		s = Step(s, cmd, dt, world)
		if world.Collides(world.PlayerAABB(s.Pos, s.Stance)) {
			t.Fatalf("tick %d: corner collision penetration at Pos=%+v", tick, s.Pos)
		}
	}

	// Jump onto the low cover crate located at X in [6, 8], Z in [-1, 1], top Y = 0.75.
	jumper := protocol.PlayerState{
		Pos:      protocol.Vec3{X: 5.0, Y: 0, Z: 0},
		Grounded: true,
	}
	landedOnCrate := false
	for tick := range 60 {
		var buttons protocol.ButtonMask
		if tick == 4 {
			buttons = protocol.ButtonJump
		}
		jumper = Step(jumper, protocol.InputCmd{MoveX: 1.0, Buttons: buttons}, dt, world)
		if world.Collides(world.PlayerAABB(jumper.Pos, jumper.Stance)) {
			t.Fatalf("tick %d: jumper penetrated crate at Pos=%+v", tick, jumper.Pos)
		}
		if jumper.Grounded && jumper.Pos.Y >= 0.74 {
			landedOnCrate = true
			break
		}
	}
	if !landedOnCrate {
		t.Fatalf("expected player to jump onto low crate (Y=0.75); final state=%+v", jumper)
	}
}

func TestStepCrouchUnderOverheadLintel(t *testing.T) {
	world := NewToyWorld()
	dt := float32(1.0 / 30.0)

	// Overhead lintel sits across X in [-10, -6], Y in [1.4, 2.4], Z in [6, 8].
	// Standing player (height 1.80 m) approaching from Z = 4 toward +Z must be blocked.
	standing := protocol.PlayerState{
		Pos:      protocol.Vec3{X: -8, Y: 0, Z: 4},
		Grounded: true,
		Stance:   protocol.StanceStanding,
	}
	for range 60 {
		standing = Step(standing, protocol.InputCmd{MoveZ: 1.0}, dt, world)
	}
	if standing.Pos.Z >= 6.0 {
		t.Fatalf("standing player should be blocked by 1.4 m lintel, got Z=%v", standing.Pos.Z)
	}

	// Crouched player (height 1.10 m) must pass under the lintel.
	crouched := protocol.PlayerState{
		Pos:      protocol.Vec3{X: -8, Y: 0, Z: 4},
		Grounded: true,
		Stance:   protocol.StanceCrouching,
	}
	for range 60 {
		crouched = Step(crouched, protocol.InputCmd{MoveZ: 1.0, Buttons: protocol.ButtonCrouch}, dt, world)
		if crouched.Pos.Z > 6.5 && crouched.Pos.Z < 7.5 {
			// Releasing crouch while underneath must keep player crouched!
			probe := Step(crouched, protocol.InputCmd{MoveZ: 1.0}, dt, world)
			if probe.Stance != protocol.StanceCrouching {
				t.Fatalf("player stood up inside low lintel at Z=%v", probe.Pos.Z)
			}
		}
	}
	if crouched.Pos.Z <= 8.5 {
		t.Fatalf("crouched player failed to pass under lintel; Z=%v", crouched.Pos.Z)
	}

	// Once clear of the lintel, releasing crouch restores standing stance.
	crouched = Step(crouched, protocol.InputCmd{}, dt, world)
	if crouched.Stance != protocol.StanceStanding {
		t.Fatalf("expected player to stand once clear of lintel, got %v", crouched.Stance)
	}
}

func BenchmarkStepZeroAllocs(b *testing.B) {
	world := NewToyWorld()
	s := protocol.PlayerState{Pos: protocol.Vec3{X: -4, Y: 0, Z: -4}, Grounded: true}
	cmd := protocol.InputCmd{MoveX: 0.5, MoveZ: 1.0, Yaw: 0.3, Buttons: protocol.ButtonSprint}
	dt := float32(1.0 / 30.0)

	b.ReportAllocs()
	for b.Loop() {
		s = Step(s, cmd, dt, world)
	}
}
