package protocol

// PlayerID uniquely identifies a connected player or bot within a match.
type PlayerID uint32

// Tick identifies a discrete, monotonically increasing fixed-timestep server
// simulation tick.
type Tick uint32

// Vec3 represents a 3D vector in world meters using a right-handed Y-up
// coordinate system (X/Z horizontal ground plane, Y vertical).
type Vec3 struct {
	X float32
	Y float32
	Z float32
}

// Stance enumerates a player's vertical posture.
type Stance uint8

const (
	// StanceStanding is the default upright posture (1.80 m collider height).
	StanceStanding Stance = 0
	// StanceCrouching is the crouched posture (1.10 m collider height, reduced speed).
	StanceCrouching Stance = 1
	// StanceProne is the prone posture reserved for extended movement mechanics.
	StanceProne Stance = 2
)

// Valid reports whether s is a defined Stance value.
func (s Stance) Valid() bool {
	return s <= StanceProne
}

// ButtonMask is a bitmask of discrete player actions sampled per input tick.
type ButtonMask uint16

const (
	// ButtonJump requests a jump impulse when grounded.
	ButtonJump ButtonMask = 1 << 0
	// ButtonSprint requests sprint speed when standing and moving.
	ButtonSprint ButtonMask = 1 << 1
	// ButtonCrouch requests the crouched stance.
	ButtonCrouch ButtonMask = 1 << 2
	// ButtonFire requests a primary weapon fire event.
	ButtonFire ButtonMask = 1 << 3
)

// PlayerState holds the complete, pointer-free kinematic state of one player
// at a single simulation tick.
//
// Keeping PlayerState strictly value-typed ensures ring buffers and snapshots
// copy states without heap allocations or GC pointer scanning.
type PlayerState struct {
	Pos      Vec3
	Vel      Vec3
	Yaw      float32
	Pitch    float32
	Grounded bool
	Stance   Stance
}

// InputCmd represents one tick of player movement and action intent.
//
// MoveX (+right) and MoveZ (+forward) are normalized to [-1, 1]; Yaw wraps in
// [-pi, pi) and Pitch clamps to [-pi/2, pi/2]. QuantizeInput produces the exact
// wire representation so server replay and client prediction stay deterministic.
type InputCmd struct {
	ClientTick Tick
	MoveX      float32
	MoveZ      float32
	Yaw        float32
	Pitch      float32
	Buttons    ButtonMask
}

// EntitySnapshot carries a single entity's replicated state along with the
// Phase 0 prediction and confidence metadata sent to observers.
type EntitySnapshot struct {
	PlayerID   PlayerID
	State      PlayerState
	Predicted  bool
	Stale      bool
	Confidence float32
}

// CorrectionStrategyHint advises observers on how to visually reconcile a
// late-input correction (evaluated head-to-head in Phase 5).
type CorrectionStrategyHint uint8

const (
	// CorrectionNone indicates the error is below the visual noise floor.
	CorrectionNone CorrectionStrategyHint = 0
	// CorrectionSmooth requests visual spring decay or catch-up replay.
	CorrectionSmooth CorrectionStrategyHint = 1
	// CorrectionSnap requests an immediate visual teleport (large or clamped error).
	CorrectionSnap CorrectionStrategyHint = 2
)

// CorrectionHint notifies observers that a player's trajectory diverged from
// previously broadcast predicted snapshots starting at FromTick.
type CorrectionHint struct {
	PlayerID       PlayerID
	FromTick       Tick
	ErrorMagnitude float32
	StrategyHint   CorrectionStrategyHint
}

// Snapshot is the per-recipient world state assembled at the Snapshot stage of
// a server tick for transmission during Egress.
type Snapshot struct {
	Tick        Tick
	Recipient   PlayerID
	Entities    []EntitySnapshot
	Corrections []CorrectionHint
}
