package sim

import (
	"math"

	"software.drimotta.dev/br-netcode/src/protocol"
)

// contactSkin separates a resolved collider face from a solid AABB by 0.1 mm so
// float32 rounding never leaves a tiny penetration on the next tick.
const contactSkin float32 = 1e-4

// Step advances a single player's kinematic state by dt seconds under input
// against static world geometry.
//
// Step is strictly pure and allocation-free: it reads world without mutating it
// and returns the next PlayerState by value. The server simulation, stall
// predictor, late-input reconciler, and client prediction all share this
// function so identical quantized inputs produce identical trajectories.
func Step(state protocol.PlayerState, input protocol.InputCmd, dt float32, world *World) protocol.PlayerState {
	if dt <= 0 {
		return state
	}

	cfg := DefaultMoveConfig()
	var floorY float32
	var boxes []AABB
	if world != nil {
		cfg = world.Config
		floorY = world.FloorY
		boxes = world.Boxes
	}

	next := state
	next.Yaw = protocol.WrapYaw(input.Yaw)
	next.Pitch = clampFloat32(input.Pitch, -math.Pi/2, math.Pi/2)

	// Update stance: crouching is always legal; standing up requires headspace
	// clearance against overhead AABBs (such as lintels or ceilings).
	if (input.Buttons & protocol.ButtonCrouch) != 0 {
		next.Stance = protocol.StanceCrouching
	} else if next.Stance != protocol.StanceStanding {
		if canStand(next.Pos, cfg, boxes) {
			next.Stance = protocol.StanceStanding
		}
	}

	// Compute normalized horizontal wish direction from yaw-rotated MoveX/MoveZ.
	// With Y-up right-handed coordinates, yaw=0 faces +Z and right is +X.
	moveX := clampFloat32(input.MoveX, -1, 1)
	moveZ := clampFloat32(input.MoveZ, -1, 1)
	sinYaw := float32(math.Sin(float64(next.Yaw)))
	cosYaw := float32(math.Cos(float64(next.Yaw)))
	wishX := moveX*cosYaw + moveZ*sinYaw
	wishZ := -moveX*sinYaw + moveZ*cosYaw

	wishMag := float32(math.Hypot(float64(wishX), float64(wishZ)))
	if wishMag > 1.0 {
		wishX /= wishMag
		wishZ /= wishMag
		wishMag = 1.0
	}

	targetSpeed := cfg.WalkSpeed
	if next.Stance == protocol.StanceCrouching || next.Stance == protocol.StanceProne {
		targetSpeed = cfg.CrouchSpeed
	} else if (input.Buttons & protocol.ButtonSprint) != 0 {
		targetSpeed = cfg.SprintSpeed
	}

	// Horizontal friction and acceleration.
	if next.Grounded {
		speed := float32(math.Hypot(float64(next.Vel.X), float64(next.Vel.Z)))
		if speed > 0 {
			drop := cfg.GroundFriction * dt
			newSpeed := speed - drop
			if newSpeed < 0 {
				newSpeed = 0
			}
			scale := newSpeed / speed
			next.Vel.X *= scale
			next.Vel.Z *= scale
		}

		if wishMag > 0 {
			desiredX := wishX * targetSpeed
			desiredZ := wishZ * targetSpeed
			dvX := desiredX - next.Vel.X
			dvZ := desiredZ - next.Vel.Z
			dvMag := float32(math.Hypot(float64(dvX), float64(dvZ)))
			maxDelta := cfg.GroundAccel * dt
			if dvMag > maxDelta && dvMag > 0 {
				scale := maxDelta / dvMag
				dvX *= scale
				dvZ *= scale
			}
			next.Vel.X += dvX
			next.Vel.Z += dvZ
		}
	} else if wishMag > 0 {
		// Preserve entry horizontal speed while allowing bounded air steering so
		// airborne strafing cannot exceed the higher of current speed or targetSpeed.
		prevSpeed := float32(math.Hypot(float64(next.Vel.X), float64(next.Vel.Z)))
		maxAirSpeed := targetSpeed
		if prevSpeed > maxAirSpeed {
			maxAirSpeed = prevSpeed
		}
		next.Vel.X += wishX * cfg.AirAccel * dt
		next.Vel.Z += wishZ * cfg.AirAccel * dt
		curSpeed := float32(math.Hypot(float64(next.Vel.X), float64(next.Vel.Z)))
		if curSpeed > maxAirSpeed && curSpeed > 0 {
			scale := maxAirSpeed / curSpeed
			next.Vel.X *= scale
			next.Vel.Z *= scale
		}
	}

	// Jump impulse and vertical gravity.
	if next.Grounded && (input.Buttons&protocol.ButtonJump) != 0 {
		next.Vel.Y = cfg.JumpSpeed
		next.Grounded = false
	}
	next.Vel.Y += cfg.Gravity * dt
	if next.Vel.Y < cfg.TerminalVel {
		next.Vel.Y = cfg.TerminalVel
	}

	// Axis-separated AABB integration (X, then Z, then Y).
	// Resolving horizontal axes independently before vertical landing allows
	// smooth wall sliding and deterministic outer-corner deflection while
	// keeping box-top walking unaffected by the supporting box below.
	r := cfg.PlayerHalfWidth
	h := cfg.ColliderHeight(next.Stance)

	// Move and resolve X.
	next.Pos.X += next.Vel.X * dt
	pBox := playerAABBAt(next.Pos, r, h)
	for i := range boxes {
		b := boxes[i]
		if pBox.Intersects(b) {
			if next.Vel.X > 0 {
				next.Pos.X = b.Min.X - r - contactSkin
			} else if next.Vel.X < 0 {
				next.Pos.X = b.Max.X + r + contactSkin
			}
			next.Vel.X = 0
			pBox = playerAABBAt(next.Pos, r, h)
		}
	}

	// Move and resolve Z.
	next.Pos.Z += next.Vel.Z * dt
	pBox = playerAABBAt(next.Pos, r, h)
	for i := range boxes {
		b := boxes[i]
		if pBox.Intersects(b) {
			if next.Vel.Z > 0 {
				next.Pos.Z = b.Min.Z - r - contactSkin
			} else if next.Vel.Z < 0 {
				next.Pos.Z = b.Max.Z + r + contactSkin
			}
			next.Vel.Z = 0
			pBox = playerAABBAt(next.Pos, r, h)
		}
	}

	// Move and resolve Y (floor and box tops/ceilings).
	next.Pos.Y += next.Vel.Y * dt
	next.Grounded = false
	if next.Pos.Y <= floorY {
		next.Pos.Y = floorY
		if next.Vel.Y < 0 {
			next.Vel.Y = 0
		}
		next.Grounded = true
	}

	pBox = playerAABBAt(next.Pos, r, h)
	for i := range boxes {
		b := boxes[i]
		if pBox.Intersects(b) {
			if next.Vel.Y <= 0 {
				// Landing flush on top face; strict AABB.Intersects ensures no
				// re-intersection on horizontal movement next tick.
				next.Pos.Y = b.Max.Y
				next.Vel.Y = 0
				next.Grounded = true
			} else {
				next.Pos.Y = b.Min.Y - h - contactSkin
				next.Vel.Y = 0
			}
			pBox = playerAABBAt(next.Pos, r, h)
		}
	}

	return next
}

func playerAABBAt(pos protocol.Vec3, r, h float32) AABB {
	return AABB{
		Min: protocol.Vec3{X: pos.X - r, Y: pos.Y, Z: pos.Z - r},
		Max: protocol.Vec3{X: pos.X + r, Y: pos.Y + h, Z: pos.Z + r},
	}
}

func canStand(pos protocol.Vec3, cfg MoveConfig, boxes []AABB) bool {
	standing := playerAABBAt(pos, cfg.PlayerHalfWidth, cfg.StandingHeight)
	for i := range boxes {
		if standing.Intersects(boxes[i]) {
			return false
		}
	}
	return true
}

func clampFloat32(v, lo, hi float32) float32 {
	if math.IsNaN(float64(v)) {
		return 0
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
