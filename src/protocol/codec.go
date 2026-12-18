package protocol

import (
	"encoding/binary"
	"errors"
	"math"
)

const (
	// PlayerStateWireSize is the fixed byte length of an encoded PlayerState:
	// 3*int32 pos (12) + 3*int16 vel (6) + uint16 yaw (2) + int16 pitch (2) + uint8 flags (1).
	PlayerStateWireSize = 23

	// InputCmdWireSize is the fixed byte length of an encoded InputCmd:
	// uint32 tick (4) + 2*int8 move axes (2) + uint16 yaw (2) + int16 pitch (2) + uint16 buttons (2).
	InputCmdWireSize = 12

	// EntitySnapshotWireSize is the fixed byte length of an encoded EntitySnapshot:
	// uint32 playerID (4) + PlayerState (23) + uint8 metaFlags (1) + uint8 confidence (1).
	EntitySnapshotWireSize = 4 + PlayerStateWireSize + 2

	// Fixed-point quantization scales chosen to fit typical battle royale world
	// dimensions and speeds within MTU-friendly wire sizes (~1200 B datagrams):
	//   pos:   1000 units/m  (1 mm precision, range +-2,147 km in int32)
	//   vel:    500 units/m/s (2 mm/s precision, range +-65.53 m/s in int16)
	//   axis:   127 units    (~0.0079 resolution over [-1, 1] in int8)
	posQuantScale   = 1000.0
	velQuantScale   = 500.0
	axisQuantScale  = 127.0
	pitchQuantScale = 32767.0
	yawQuantBuckets = 65536.0
	confQuantScale  = 255.0

	stateFlagGrounded uint8 = 1 << 0
	stateFlagStance   uint8 = 0x06 // bits 1..2

	entityFlagPredicted uint8 = 1 << 0
	entityFlagStale     uint8 = 1 << 1
)

var (
	// ErrBufferTooShort is returned when an encode/decode slice is smaller than
	// the required fixed wire size.
	ErrBufferTooShort = errors.New("protocol: buffer too short")

	// ErrInvalidStance is returned when encoding or decoding an undefined Stance.
	ErrInvalidStance = errors.New("protocol: invalid stance value")
)

// EncodePlayerState writes s into dst using fixed-point little-endian encoding
// and returns the number of bytes written (PlayerStateWireSize).
func EncodePlayerState(dst []byte, s PlayerState) (int, error) {
	if len(dst) < PlayerStateWireSize {
		return 0, ErrBufferTooShort
	}
	if !s.Stance.Valid() {
		return 0, ErrInvalidStance
	}

	binary.LittleEndian.PutUint32(dst[0:4], uint32(quantizePos(s.Pos.X)))
	binary.LittleEndian.PutUint32(dst[4:8], uint32(quantizePos(s.Pos.Y)))
	binary.LittleEndian.PutUint32(dst[8:12], uint32(quantizePos(s.Pos.Z)))

	binary.LittleEndian.PutUint16(dst[12:14], uint16(quantizeVel(s.Vel.X)))
	binary.LittleEndian.PutUint16(dst[14:16], uint16(quantizeVel(s.Vel.Y)))
	binary.LittleEndian.PutUint16(dst[16:18], uint16(quantizeVel(s.Vel.Z)))

	binary.LittleEndian.PutUint16(dst[18:20], quantizeYaw(s.Yaw))
	binary.LittleEndian.PutUint16(dst[20:22], uint16(quantizePitch(s.Pitch)))

	var flags uint8
	if s.Grounded {
		flags |= stateFlagGrounded
	}
	flags |= (uint8(s.Stance) << 1) & stateFlagStance
	dst[22] = flags

	return PlayerStateWireSize, nil
}

// DecodePlayerState reads a fixed-point PlayerState from src and returns the
// decoded value and bytes consumed (PlayerStateWireSize).
func DecodePlayerState(src []byte) (PlayerState, int, error) {
	if len(src) < PlayerStateWireSize {
		return PlayerState{}, 0, ErrBufferTooShort
	}

	flags := src[22]
	stance := Stance((flags & stateFlagStance) >> 1)
	if !stance.Valid() {
		return PlayerState{}, 0, ErrInvalidStance
	}

	s := PlayerState{
		Pos: Vec3{
			X: dequantizePos(int32(binary.LittleEndian.Uint32(src[0:4]))),
			Y: dequantizePos(int32(binary.LittleEndian.Uint32(src[4:8]))),
			Z: dequantizePos(int32(binary.LittleEndian.Uint32(src[8:12]))),
		},
		Vel: Vec3{
			X: dequantizeVel(int16(binary.LittleEndian.Uint16(src[12:14]))),
			Y: dequantizeVel(int16(binary.LittleEndian.Uint16(src[14:16]))),
			Z: dequantizeVel(int16(binary.LittleEndian.Uint16(src[16:18]))),
		},
		Yaw:      dequantizeYaw(binary.LittleEndian.Uint16(src[18:20])),
		Pitch:    dequantizePitch(int16(binary.LittleEndian.Uint16(src[20:22]))),
		Grounded: (flags & stateFlagGrounded) != 0,
		Stance:   stance,
	}
	return s, PlayerStateWireSize, nil
}

// EncodeInputCmd writes cmd into dst using quantized little-endian encoding and
// returns the number of bytes written (InputCmdWireSize).
func EncodeInputCmd(dst []byte, cmd InputCmd) (int, error) {
	if len(dst) < InputCmdWireSize {
		return 0, ErrBufferTooShort
	}

	binary.LittleEndian.PutUint32(dst[0:4], uint32(cmd.ClientTick))
	dst[4] = byte(quantizeAxis(cmd.MoveX))
	dst[5] = byte(quantizeAxis(cmd.MoveZ))
	binary.LittleEndian.PutUint16(dst[6:8], quantizeYaw(cmd.Yaw))
	binary.LittleEndian.PutUint16(dst[8:10], uint16(quantizePitch(cmd.Pitch)))
	binary.LittleEndian.PutUint16(dst[10:12], uint16(cmd.Buttons))

	return InputCmdWireSize, nil
}

// DecodeInputCmd reads a quantized InputCmd from src and returns the decoded
// command and bytes consumed (InputCmdWireSize).
func DecodeInputCmd(src []byte) (InputCmd, int, error) {
	if len(src) < InputCmdWireSize {
		return InputCmd{}, 0, ErrBufferTooShort
	}

	cmd := InputCmd{
		ClientTick: Tick(binary.LittleEndian.Uint32(src[0:4])),
		MoveX:      dequantizeAxis(int8(src[4])),
		MoveZ:      dequantizeAxis(int8(src[5])),
		Yaw:        dequantizeYaw(binary.LittleEndian.Uint16(src[6:8])),
		Pitch:      dequantizePitch(int16(binary.LittleEndian.Uint16(src[8:10]))),
		Buttons:    ButtonMask(binary.LittleEndian.Uint16(src[10:12])),
	}
	return cmd, InputCmdWireSize, nil
}

// EncodeEntitySnapshot writes es into dst and returns EntitySnapshotWireSize.
func EncodeEntitySnapshot(dst []byte, es EntitySnapshot) (int, error) {
	if len(dst) < EntitySnapshotWireSize {
		return 0, ErrBufferTooShort
	}

	binary.LittleEndian.PutUint32(dst[0:4], uint32(es.PlayerID))
	if _, err := EncodePlayerState(dst[4:4+PlayerStateWireSize], es.State); err != nil {
		return 0, err
	}

	var meta uint8
	if es.Predicted {
		meta |= entityFlagPredicted
	}
	if es.Stale {
		meta |= entityFlagStale
	}
	dst[4+PlayerStateWireSize] = meta
	dst[5+PlayerStateWireSize] = quantizeConfidence(es.Confidence)

	return EntitySnapshotWireSize, nil
}

// DecodeEntitySnapshot reads an EntitySnapshot from src and returns the decoded
// snapshot and EntitySnapshotWireSize.
func DecodeEntitySnapshot(src []byte) (EntitySnapshot, int, error) {
	if len(src) < EntitySnapshotWireSize {
		return EntitySnapshot{}, 0, ErrBufferTooShort
	}

	id := PlayerID(binary.LittleEndian.Uint32(src[0:4]))
	state, _, err := DecodePlayerState(src[4 : 4+PlayerStateWireSize])
	if err != nil {
		return EntitySnapshot{}, 0, err
	}
	meta := src[4+PlayerStateWireSize]
	conf := dequantizeConfidence(src[5+PlayerStateWireSize])

	return EntitySnapshot{
		PlayerID:   id,
		State:      state,
		Predicted:  (meta & entityFlagPredicted) != 0,
		Stale:      (meta & entityFlagStale) != 0,
		Confidence: conf,
	}, EntitySnapshotWireSize, nil
}

// QuantizeInput returns the wire-quantized equivalent of cmd without allocating.
//
// Running client prediction and server simulation on QuantizeInput(cmd) guarantees
// both sides see identical floating-point inputs after wire transport.
func QuantizeInput(cmd InputCmd) InputCmd {
	return InputCmd{
		ClientTick: cmd.ClientTick,
		MoveX:      dequantizeAxis(quantizeAxis(cmd.MoveX)),
		MoveZ:      dequantizeAxis(quantizeAxis(cmd.MoveZ)),
		Yaw:        dequantizeYaw(quantizeYaw(cmd.Yaw)),
		Pitch:      dequantizePitch(quantizePitch(cmd.Pitch)),
		Buttons:    cmd.Buttons,
	}
}

// WrapYaw normalizes an angle in radians into the canonical interval [-pi, pi).
func WrapYaw(rad float32) float32 {
	r := math.Mod(float64(rad)+math.Pi, 2*math.Pi)
	if r < 0 {
		r += 2 * math.Pi
	}
	r -= math.Pi
	// Guard against float32 rounding pushing values very close to +pi onto +pi.
	out := float32(r)
	if out >= math.Pi {
		out = -math.Pi
	}
	return out
}

func quantizePos(v float32) int32 {
	scaled := math.Round(float64(v) * posQuantScale)
	if scaled > math.MaxInt32 {
		return math.MaxInt32
	}
	if scaled < math.MinInt32 {
		return math.MinInt32
	}
	return int32(scaled)
}

func dequantizePos(q int32) float32 {
	return float32(float64(q) / posQuantScale)
}

func quantizeVel(v float32) int16 {
	scaled := math.Round(float64(v) * velQuantScale)
	if scaled > math.MaxInt16 {
		return math.MaxInt16
	}
	if scaled < math.MinInt16 {
		return math.MinInt16
	}
	return int16(scaled)
}

func dequantizeVel(q int16) float32 {
	return float32(float64(q) / velQuantScale)
}

func quantizeAxis(v float32) int8 {
	c := clamp64(float64(v), -1.0, 1.0)
	return int8(math.Round(c * axisQuantScale))
}

func dequantizeAxis(q int8) float32 {
	return float32(float64(q) / axisQuantScale)
}

func quantizeYaw(rad float32) uint16 {
	// Map [-pi, pi) uniformly onto 65536 buckets so -pi and +pi wrap seamlessly.
	wrapped := float64(WrapYaw(rad))
	norm := (wrapped + math.Pi) / (2 * math.Pi)
	bucket := int(math.Round(norm * yawQuantBuckets))
	if bucket >= int(yawQuantBuckets) || bucket < 0 {
		bucket = 0
	}
	return uint16(bucket)
}

func dequantizeYaw(q uint16) float32 {
	norm := float64(q) / yawQuantBuckets
	return float32(norm*2*math.Pi - math.Pi)
}

func quantizePitch(rad float32) int16 {
	c := clamp64(float64(rad), -math.Pi/2, math.Pi/2)
	return int16(math.Round((c / (math.Pi / 2)) * pitchQuantScale))
}

func dequantizePitch(q int16) float32 {
	return float32((float64(q) / pitchQuantScale) * (math.Pi / 2))
}

func quantizeConfidence(c float32) uint8 {
	clamped := clamp64(float64(c), 0.0, 1.0)
	return uint8(math.Round(clamped * confQuantScale))
}

func dequantizeConfidence(q uint8) float32 {
	return float32(float64(q) / confQuantScale)
}

func clamp64(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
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
