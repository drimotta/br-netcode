package sim

import "software.drimotta.dev/br-netcode/src/protocol"

// AABB represents a static axis-aligned bounding box in world meters
// (X/Z horizontal plane, Y vertical up).
type AABB struct {
	Min protocol.Vec3
	Max protocol.Vec3
}

// Intersects reports whether a and b overlap with positive volume on all three
// axes.
//
// Strict inequality (< and >) is deliberate: resting flush on top of a floor
// box (a.Min.Y == b.Max.Y) or sliding flush against a wall face must not count
// as a collision penetration.
func (a AABB) Intersects(b AABB) bool {
	return a.Min.X < b.Max.X && a.Max.X > b.Min.X &&
		a.Min.Y < b.Max.Y && a.Max.Y > b.Min.Y &&
		a.Min.Z < b.Max.Z && a.Max.Z > b.Min.Z
}

// ContainsPoint reports whether p lies within or on the boundary of a.
func (a AABB) ContainsPoint(p protocol.Vec3) bool {
	return p.X >= a.Min.X && p.X <= a.Max.X &&
		p.Y >= a.Min.Y && p.Y <= a.Max.Y &&
		p.Z >= a.Min.Z && p.Z <= a.Max.Z
}

// MoveConfig defines the character movement and collider parameters used by
// Step. Defaults match docs/POLICY.md section 2.
type MoveConfig struct {
	WalkSpeed       float32
	SprintSpeed     float32
	CrouchSpeed     float32
	GroundAccel     float32
	GroundFriction  float32
	AirAccel        float32
	Gravity         float32
	JumpSpeed       float32
	TerminalVel     float32
	PlayerHalfWidth float32
	StandingHeight  float32
	CrouchingHeight float32
}

// DefaultMoveConfig returns the baseline movement parameters anchored in
// docs/POLICY.md.
func DefaultMoveConfig() MoveConfig {
	return MoveConfig{
		WalkSpeed:       4.5,
		SprintSpeed:     6.5,
		CrouchSpeed:     2.5,
		GroundAccel:     35.0,
		GroundFriction:  28.0,
		AirAccel:        10.0,
		Gravity:         -18.0,
		JumpSpeed:       5.5,
		TerminalVel:     -40.0,
		PlayerHalfWidth: 0.35,
		StandingHeight:  1.80,
		CrouchingHeight: 1.10,
	}
}

// ColliderHeight returns the vertical collider height in meters for stance.
func (c MoveConfig) ColliderHeight(stance protocol.Stance) float32 {
	if stance == protocol.StanceCrouching || stance == protocol.StanceProne {
		return c.CrouchingHeight
	}
	return c.StandingHeight
}

// World holds the immutable static AABB geometry and movement configuration
// shared across simulation ticks and late-input replays.
type World struct {
	FloorY float32
	Boxes  []AABB
	Config MoveConfig
}

// PlayerAABB constructs the world-space axis-aligned bounding box for a player
// standing at pos (bottom-center anchor) in the given stance.
func (w *World) PlayerAABB(pos protocol.Vec3, stance protocol.Stance) AABB {
	cfg := DefaultMoveConfig()
	if w != nil {
		cfg = w.Config
	}
	r := cfg.PlayerHalfWidth
	h := cfg.ColliderHeight(stance)
	return AABB{
		Min: protocol.Vec3{X: pos.X - r, Y: pos.Y, Z: pos.Z - r},
		Max: protocol.Vec3{X: pos.X + r, Y: pos.Y + h, Z: pos.Z + r},
	}
}

// Collides reports whether box penetrates the floor plane or any static AABB
// in w.
func (w *World) Collides(box AABB) bool {
	if w == nil {
		return box.Min.Y < 0
	}
	if box.Min.Y < w.FloorY {
		return true
	}
	for i := range w.Boxes {
		if box.Intersects(w.Boxes[i]) {
			return true
		}
	}
	return false
}

// NewToyWorld constructs the Phase 1 2.5D test arena (40 m x 40 m) containing
// perimeter walls, a central L-shaped building corner, a narrow doorway
// corridor, a jumpable cover crate, a tall pillar, and a crouch-clearance
// overhead lintel to exercise wall-corner and smoothing edge cases.
func NewToyWorld() *World {
	return &World{
		FloorY: 0,
		Config: DefaultMoveConfig(),
		Boxes: []AABB{
			// Outer perimeter walls enclosing X, Z in [-20, 20].
			{Min: protocol.Vec3{X: -21, Y: 0, Z: -21}, Max: protocol.Vec3{X: 21, Y: 4, Z: -20}},
			{Min: protocol.Vec3{X: -21, Y: 0, Z: 20}, Max: protocol.Vec3{X: 21, Y: 4, Z: 21}},
			{Min: protocol.Vec3{X: -21, Y: 0, Z: -20}, Max: protocol.Vec3{X: -20, Y: 4, Z: 20}},
			{Min: protocol.Vec3{X: 20, Y: 0, Z: -20}, Max: protocol.Vec3{X: 21, Y: 4, Z: 20}},

			// Central L-shaped structure creating sharp 90-degree inner and outer corners.
			{Min: protocol.Vec3{X: -1, Y: 0, Z: -1}, Max: protocol.Vec3{X: 4, Y: 3, Z: 0}},
			{Min: protocol.Vec3{X: -1, Y: 0, Z: 0}, Max: protocol.Vec3{X: 0, Y: 3, Z: 5}},

			// Narrow doorway/chokepoint corridor (2 m gap between X=-5 and X=-3 at Z=-8).
			{Min: protocol.Vec3{X: -12, Y: 0, Z: -9}, Max: protocol.Vec3{X: -5, Y: 3, Z: -8}},
			{Min: protocol.Vec3{X: -3, Y: 0, Z: -9}, Max: protocol.Vec3{X: 4, Y: 3, Z: -8}},

			// Low jumpable cover crate (0.75 m tall, comfortably below jump apex ~0.84 m).
			{Min: protocol.Vec3{X: 6, Y: 0, Z: -1}, Max: protocol.Vec3{X: 8, Y: 0.75, Z: 1}},

			// Tall standalone cover pillar for strafing/orbiting corner cases.
			{Min: protocol.Vec3{X: 8, Y: 0, Z: 7}, Max: protocol.Vec3{X: 10, Y: 3, Z: 9}},

			// Overhead lintel (bottom Y=1.4 m): blocks standing (1.8 m), allows crouch (1.1 m).
			{Min: protocol.Vec3{X: -10, Y: 1.4, Z: 6}, Max: protocol.Vec3{X: -6, Y: 2.4, Z: 8}},
		},
	}
}
