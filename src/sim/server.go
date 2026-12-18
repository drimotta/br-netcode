package sim

import (
	"context"
	"errors"
	"slices"
	"time"

	"software.drimotta.dev/br-netcode/src/history"
	"software.drimotta.dev/br-netcode/src/protocol"
)

const (
	// DefaultTickRate is the default fixed server simulation frequency (30 Hz).
	DefaultTickRate = 30
	// DefaultHistoryDurationMs is the default per-player history retention (3 s).
	DefaultHistoryDurationMs = 3000
	defaultMaxCatchUpTicks   = 5
)

// ErrInvalidTickRate is returned when ServerConfig.TickRate is negative.
var ErrInvalidTickRate = errors.New("sim: tick rate must be positive")

// TickPhase identifies each ordered stage within a single server simulation tick.
type TickPhase uint8

const (
	// PhaseIngress drains and partitions incoming client inputs.
	PhaseIngress TickPhase = iota
	// PhaseReconcile replays bounded late inputs and emits correction hints.
	PhaseReconcile
	// PhaseStep advances every player through Step using real or synthesized input.
	PhaseStep
	// PhaseHistoryWrite appends tick states into each player's history ring buffers.
	PhaseHistoryWrite
	// PhaseAOI selects the visible entity set for each recipient player.
	PhaseAOI
	// PhaseSnapshot assembles per-recipient snapshots with prediction metadata.
	PhaseSnapshot
	// PhaseEgress hands assembled snapshots to the transport or test harness.
	PhaseEgress
)

// String returns a human-readable name for p.
func (p TickPhase) String() string {
	switch p {
	case PhaseIngress:
		return "Ingress"
	case PhaseReconcile:
		return "LateInputReconcile"
	case PhaseStep:
		return "Step"
	case PhaseHistoryWrite:
		return "HistoryWrite"
	case PhaseAOI:
		return "AOI"
	case PhaseSnapshot:
		return "Snapshot"
	case PhaseEgress:
		return "Egress"
	default:
		return "Unknown"
	}
}

// IncomingInput pairs a player identifier with a received InputCmd.
type IncomingInput struct {
	PlayerID protocol.PlayerID
	Cmd      protocol.InputCmd
}

// HistoryEntry is the pointer-free value stored per tick inside each player's
// broadcast and authoritative history ring buffers.
type HistoryEntry struct {
	State      protocol.PlayerState
	Input      protocol.InputCmd
	Predicted  bool
	Stale      bool
	Confidence float32
}

// InputIngress supplies incoming player inputs at the start of each tick.
type InputIngress interface {
	Drain(currentTick protocol.Tick) []IncomingInput
}

// LateReconciler processes inputs targeting ticks earlier than currentTick and
// returns any observer correction hints generated during rewind/replay.
type LateReconciler interface {
	Reconcile(currentTick protocol.Tick, late []IncomingInput, s *Server) []protocol.CorrectionHint
}

// InputPredictor synthesizes an InputCmd when a player has no real input queued
// for tick, returning the synthesized input, prediction confidence in [0, 1],
// and whether the player has entered the Stale stage.
type InputPredictor interface {
	Synthesize(
		playerID protocol.PlayerID,
		tick protocol.Tick,
		state protocol.PlayerState,
		hist *history.RingBuffer[HistoryEntry],
	) (cmd protocol.InputCmd, confidence float32, stale bool)
}

// AOIFilter selects the subset of active player IDs visible to recipient on
// tick, appending into dst and returning the resulting slice.
type AOIFilter interface {
	Select(recipient protocol.PlayerID, tick protocol.Tick, allPlayers []protocol.PlayerID, dst []protocol.PlayerID) []protocol.PlayerID
}

// SnapshotEgress delivers assembled per-recipient snapshots at the end of a tick.
type SnapshotEgress interface {
	Emit(tick protocol.Tick, snapshots []protocol.Snapshot)
}

// ServerConfig configures a fixed-timestep Server instance. Zero values pick
// Phase 0/1 defaults (30 Hz, 3000 ms history, NewToyWorld, all-players AOI).
type ServerConfig struct {
	TickRate          int
	HistoryDurationMs int
	MaxCatchUpTicks   int
	World             *World
	Ingress           InputIngress
	Reconciler        LateReconciler
	Predictor         InputPredictor
	AOI               AOIFilter
	Egress            SnapshotEgress
	OnPhase           func(phase TickPhase, tick protocol.Tick)
}

type playerSlot struct {
	id         protocol.PlayerID
	state      protocol.PlayerState
	lastInput  protocol.InputCmd
	predicted  bool
	stale      bool
	confidence float32
	broadcast  *history.RingBuffer[HistoryEntry]
	auth       *history.RingBuffer[HistoryEntry]
}

// Server orchestrates the fixed-timestep simulation loop in the canonical phase
// order: Ingress -> Late-input reconcile -> Step -> History write -> AOI ->
// Snapshot -> Egress.
//
// Players are stepped and serialized in ascending PlayerID order so execution is
// deterministic regardless of Go map iteration order.
type Server struct {
	tickRate        int
	tickInterval    time.Duration
	dt              float32
	historyCap      int
	maxCatchUpTicks int
	world           *World

	ingress    InputIngress
	reconciler LateReconciler
	predictor  InputPredictor
	aoi        AOIFilter
	egress     SnapshotEgress
	onPhase    func(TickPhase, protocol.Tick)

	currentTick protocol.Tick
	accumulator time.Duration

	players     map[protocol.PlayerID]*playerSlot
	playerOrder []protocol.PlayerID

	// Reusable per-tick buffers to avoid heap allocations on steady-state ticks.
	queuedInputs   []IncomingInput
	futureInputs   []IncomingInput
	ingressScratch []IncomingInput
	lateInputs     []IncomingInput
	currentInputs  map[protocol.PlayerID]protocol.InputCmd
	corrections    []protocol.CorrectionHint
	aoiLists       [][]protocol.PlayerID
	snapshots      []protocol.Snapshot
}

// NewServer creates a Server with the provided configuration.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.TickRate < 0 {
		return nil, ErrInvalidTickRate
	}
	tickRate := cfg.TickRate
	if tickRate == 0 {
		tickRate = DefaultTickRate
	}
	histMs := cfg.HistoryDurationMs
	if histMs <= 0 {
		histMs = DefaultHistoryDurationMs
	}
	maxCatchUp := cfg.MaxCatchUpTicks
	if maxCatchUp <= 0 {
		maxCatchUp = defaultMaxCatchUpTicks
	}
	world := cfg.World
	if world == nil {
		world = NewToyWorld()
	}

	return &Server{
		tickRate:        tickRate,
		tickInterval:    time.Second / time.Duration(tickRate),
		dt:              float32(1.0) / float32(tickRate),
		historyCap:      history.CapacityForDuration(histMs, tickRate),
		maxCatchUpTicks: maxCatchUp,
		world:           world,
		ingress:         cfg.Ingress,
		reconciler:      cfg.Reconciler,
		predictor:       cfg.Predictor,
		aoi:             cfg.AOI,
		egress:          cfg.Egress,
		onPhase:         cfg.OnPhase,
		players:         make(map[protocol.PlayerID]*playerSlot),
		currentInputs:   make(map[protocol.PlayerID]protocol.InputCmd),
	}, nil
}

// TickRate returns the server's configured simulation frequency in Hz.
func (s *Server) TickRate() int {
	return s.tickRate
}

// TickInterval returns the fixed duration of one simulation tick.
func (s *Server) TickInterval() time.Duration {
	return s.tickInterval
}

// CurrentTick returns the next simulation tick to be executed.
func (s *Server) CurrentTick() protocol.Tick {
	return s.currentTick
}

// World returns the immutable static world geometry used by Step.
func (s *Server) World() *World {
	return s.world
}

// AddPlayer registers a player with its initial kinematic state and allocates
// fixed-capacity broadcast and authoritative history ring buffers.
func (s *Server) AddPlayer(id protocol.PlayerID, initial protocol.PlayerState) {
	if existing, ok := s.players[id]; ok {
		existing.state = initial
		return
	}
	s.players[id] = &playerSlot{
		id:         id,
		state:      initial,
		confidence: 1.0,
		broadcast:  history.NewRingBuffer[HistoryEntry](s.historyCap),
		auth:       history.NewRingBuffer[HistoryEntry](s.historyCap),
	}
	s.playerOrder = append(s.playerOrder, id)
	slices.Sort(s.playerOrder)
}

// RemovePlayer unregisters a player from subsequent simulation ticks.
func (s *Server) RemovePlayer(id protocol.PlayerID) {
	if _, ok := s.players[id]; !ok {
		return
	}
	delete(s.players, id)
	s.playerOrder = slices.DeleteFunc(s.playerOrder, func(pid protocol.PlayerID) bool {
		return pid == id
	})
}

// PlayerState returns the current simulated state for player id.
func (s *Server) PlayerState(id protocol.PlayerID) (protocol.PlayerState, bool) {
	p, ok := s.players[id]
	if !ok {
		return protocol.PlayerState{}, false
	}
	return p.state, true
}

// SetPlayerState updates the live state for player id (used by LateReconciler
// after bounded replay). Returns false if id is not registered.
func (s *Server) SetPlayerState(id protocol.PlayerID, state protocol.PlayerState) bool {
	p, ok := s.players[id]
	if !ok {
		return false
	}
	p.state = state
	return true
}

// BroadcastHistory returns player id's broadcast history ring buffer.
func (s *Server) BroadcastHistory(id protocol.PlayerID) (*history.RingBuffer[HistoryEntry], bool) {
	p, ok := s.players[id]
	if !ok {
		return nil, false
	}
	return p.broadcast, true
}

// AuthoritativeHistory returns player id's authoritative history ring buffer.
func (s *Server) AuthoritativeHistory(id protocol.PlayerID) (*history.RingBuffer[HistoryEntry], bool) {
	p, ok := s.players[id]
	if !ok {
		return nil, false
	}
	return p.auth, true
}

// EnqueueInput queues a player input command to be drained at the Ingress stage
// of the next tick.
func (s *Server) EnqueueInput(id protocol.PlayerID, cmd protocol.InputCmd) {
	s.queuedInputs = append(s.queuedInputs, IncomingInput{
		PlayerID: id,
		Cmd:      cmd,
	})
}

// Tick executes exactly one fixed-timestep simulation tick across all seven
// phases in order, increments CurrentTick, and returns the completed tick.
func (s *Server) Tick() protocol.Tick {
	tick := s.currentTick

	// 1. Ingress
	s.notifyPhase(PhaseIngress, tick)
	s.runIngress(tick)

	// 2. Late-input reconcile
	s.notifyPhase(PhaseReconcile, tick)
	s.corrections = s.corrections[:0]
	if s.reconciler != nil {
		if hints := s.reconciler.Reconcile(tick, s.lateInputs, s); len(hints) > 0 {
			s.corrections = append(s.corrections, hints...)
		}
	}

	// 3. Step (real or synthesized inputs)
	s.notifyPhase(PhaseStep, tick)
	for _, id := range s.playerOrder {
		p := s.players[id]
		if cmd, ok := s.currentInputs[id]; ok {
			p.lastInput = cmd
			p.predicted = false
			p.stale = false
			p.confidence = 1.0
		} else {
			cmd, conf, stale := s.synthesizeInput(p, tick)
			p.lastInput = protocol.QuantizeInput(cmd)
			p.predicted = true
			p.stale = stale
			p.confidence = conf
		}
		p.state = Step(p.state, p.lastInput, s.dt, s.world)
	}

	// 4. History write
	s.notifyPhase(PhaseHistoryWrite, tick)
	for _, id := range s.playerOrder {
		p := s.players[id]
		entry := HistoryEntry{
			State:      p.state,
			Input:      p.lastInput,
			Predicted:  p.predicted,
			Stale:      p.stale,
			Confidence: p.confidence,
		}
		p.broadcast.Write(tick, entry)
		p.auth.Write(tick, entry)
	}

	// 5. AOI
	s.notifyPhase(PhaseAOI, tick)
	nPlayers := len(s.playerOrder)
	if cap(s.aoiLists) < nPlayers {
		s.aoiLists = make([][]protocol.PlayerID, nPlayers)
	} else {
		s.aoiLists = s.aoiLists[:nPlayers]
	}
	for i, recipient := range s.playerOrder {
		if s.aoi != nil {
			s.aoiLists[i] = s.aoi.Select(recipient, tick, s.playerOrder, s.aoiLists[i][:0])
		} else {
			s.aoiLists[i] = append(s.aoiLists[i][:0], s.playerOrder...)
		}
	}

	// 6. Snapshot
	s.notifyPhase(PhaseSnapshot, tick)
	if cap(s.snapshots) < nPlayers {
		s.snapshots = make([]protocol.Snapshot, nPlayers)
	} else {
		s.snapshots = s.snapshots[:nPlayers]
	}
	for i, recipient := range s.playerOrder {
		visible := s.aoiLists[i]
		entities := s.snapshots[i].Entities[:0]
		for _, eid := range visible {
			ep, ok := s.players[eid]
			if !ok {
				continue
			}
			entities = append(entities, protocol.EntitySnapshot{
				PlayerID:   eid,
				State:      ep.state,
				Predicted:  ep.predicted,
				Stale:      ep.stale,
				Confidence: ep.confidence,
			})
		}
		s.snapshots[i] = protocol.Snapshot{
			Tick:        tick,
			Recipient:   recipient,
			Entities:    entities,
			Corrections: s.corrections,
		}
	}

	// 7. Egress
	s.notifyPhase(PhaseEgress, tick)
	if s.egress != nil {
		s.egress.Emit(tick, s.snapshots)
	}

	s.currentTick++
	return tick
}

// Advance accumulates elapsed time and executes one fixed-timestep Tick for
// each full TickInterval elapsed, capped at MaxCatchUpTicks to prevent a
// spiral of death under transient host stalls. Returns the number of ticks run.
func (s *Server) Advance(elapsed time.Duration) int {
	if elapsed <= 0 {
		return 0
	}
	s.accumulator += elapsed
	ran := 0
	for s.accumulator >= s.tickInterval && ran < s.maxCatchUpTicks {
		s.Tick()
		s.accumulator -= s.tickInterval
		ran++
	}
	// Drop excess lag when hitting the catch-up cap so recovery stays bounded.
	if ran == s.maxCatchUpTicks && s.accumulator >= s.tickInterval {
		s.accumulator = 0
	}
	return ran
}

// Run drives the fixed-timestep loop against monotonic wall-clock time until
// ctx is canceled.
func (s *Server) Run(ctx context.Context) {
	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()

	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.Advance(now.Sub(last))
			last = now
		}
	}
}

func (s *Server) notifyPhase(phase TickPhase, tick protocol.Tick) {
	if s.onPhase != nil {
		s.onPhase(phase, tick)
	}
}

func (s *Server) runIngress(tick protocol.Tick) {
	s.lateInputs = s.lateInputs[:0]
	clear(s.currentInputs)

	// Re-evaluate previously buffered future inputs alongside newly arrived ones
	// using a reusable scratch buffer to keep steady-state ticks allocation-free.
	s.ingressScratch = append(s.ingressScratch[:0], s.futureInputs...)
	s.futureInputs = s.futureInputs[:0]

	if len(s.queuedInputs) > 0 {
		s.ingressScratch = append(s.ingressScratch, s.queuedInputs...)
		s.queuedInputs = s.queuedInputs[:0]
	}
	if s.ingress != nil {
		s.ingressScratch = append(s.ingressScratch, s.ingress.Drain(tick)...)
	}

	for _, item := range s.ingressScratch {
		if _, ok := s.players[item.PlayerID]; !ok {
			continue
		}
		item.Cmd = protocol.QuantizeInput(item.Cmd)
		switch {
		case item.Cmd.ClientTick < tick:
			s.lateInputs = append(s.lateInputs, item)
		case item.Cmd.ClientTick == tick:
			s.currentInputs[item.PlayerID] = item.Cmd
		default:
			s.futureInputs = append(s.futureInputs, item)
		}
	}
}

func (s *Server) synthesizeInput(p *playerSlot, tick protocol.Tick) (protocol.InputCmd, float32, bool) {
	if s.predictor != nil {
		return s.predictor.Synthesize(p.id, tick, p.state, p.broadcast)
	}
	// Phase 1 default fallback: hold zero movement while keeping current heading.
	return protocol.InputCmd{
		ClientTick: tick,
		Yaw:        p.state.Yaw,
		Pitch:      p.state.Pitch,
	}, 0, false
}
