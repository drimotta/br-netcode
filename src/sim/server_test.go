package sim

import (
	"context"
	"reflect"
	"testing"
	"time"

	"software.drimotta.dev/br-netcode/src/history"
	"software.drimotta.dev/br-netcode/src/protocol"
)

type spyReconciler struct {
	received [][]IncomingInput
	hints    []protocol.CorrectionHint
}

func (r *spyReconciler) Reconcile(_ protocol.Tick, late []IncomingInput, _ *Server) []protocol.CorrectionHint {
	cp := append([]IncomingInput(nil), late...)
	r.received = append(r.received, cp)
	return r.hints
}

type spyPredictor struct {
	calls int
	cmd   protocol.InputCmd
	conf  float32
	stale bool
}

func (p *spyPredictor) Synthesize(_ protocol.PlayerID, tick protocol.Tick, _ protocol.PlayerState, _ *history.RingBuffer[HistoryEntry]) (protocol.InputCmd, float32, bool) {
	p.calls++
	c := p.cmd
	c.ClientTick = tick
	return c, p.conf, p.stale
}

type spyAOI struct {
	allow map[protocol.PlayerID][]protocol.PlayerID
}

func (a *spyAOI) Select(recipient protocol.PlayerID, _ protocol.Tick, _ []protocol.PlayerID, dst []protocol.PlayerID) []protocol.PlayerID {
	return append(dst[:0], a.allow[recipient]...)
}

type spyEgress struct {
	batches [][]protocol.Snapshot
}

func (e *spyEgress) Emit(_ protocol.Tick, snapshots []protocol.Snapshot) {
	cp := make([]protocol.Snapshot, len(snapshots))
	for i, snap := range snapshots {
		cp[i] = protocol.Snapshot{
			Tick:        snap.Tick,
			Recipient:   snap.Recipient,
			Entities:    append([]protocol.EntitySnapshot(nil), snap.Entities...),
			Corrections: append([]protocol.CorrectionHint(nil), snap.Corrections...),
		}
	}
	e.batches = append(e.batches, cp)
}

func TestServerTickPhaseOrder(t *testing.T) {
	var order []TickPhase
	srv, err := NewServer(ServerConfig{
		TickRate: 30,
		OnPhase: func(phase TickPhase, _ protocol.Tick) {
			order = append(order, phase)
		},
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	srv.AddPlayer(1, protocol.PlayerState{Grounded: true})

	srv.Tick()

	want := []TickPhase{
		PhaseIngress,
		PhaseReconcile,
		PhaseStep,
		PhaseHistoryWrite,
		PhaseAOI,
		PhaseSnapshot,
		PhaseEgress,
	}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("phase order = %v, want %v", order, want)
	}
}

func TestServerRealAndSynthesizedInputsHistoryAOIAndEgress(t *testing.T) {
	reconciler := &spyReconciler{
		hints: []protocol.CorrectionHint{
			{PlayerID: 2, FromTick: 0, ErrorMagnitude: 0.4, StrategyHint: protocol.CorrectionSmooth},
		},
	}
	predictor := &spyPredictor{
		cmd:  protocol.InputCmd{MoveX: 1.0},
		conf: 0.75,
	}
	aoi := &spyAOI{
		allow: map[protocol.PlayerID][]protocol.PlayerID{
			1: {1, 2},
			2: {2}, // player 2 only receives itself in AOI
		},
	}
	egress := &spyEgress{}

	srv, err := NewServer(ServerConfig{
		TickRate:          30,
		HistoryDurationMs: 3000,
		World:             NewToyWorld(),
		Reconciler:        reconciler,
		Predictor:         predictor,
		AOI:               aoi,
		Egress:            egress,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	srv.AddPlayer(1, protocol.PlayerState{Pos: protocol.Vec3{X: -4, Y: 0, Z: -4}, Grounded: true})
	srv.AddPlayer(2, protocol.PlayerState{Pos: protocol.Vec3{X: 4, Y: 0, Z: -4}, Grounded: true})

	// Tick 0: player 1 sends real forward input; player 2 stalls (predictor runs).
	srv.EnqueueInput(1, protocol.InputCmd{ClientTick: 0, MoveZ: 1.0})
	doneTick := srv.Tick()
	if doneTick != 0 || srv.CurrentTick() != 1 {
		t.Fatalf("tick progression mismatch: done=%d, current=%d", doneTick, srv.CurrentTick())
	}

	if predictor.calls != 1 {
		t.Fatalf("expected predictor called once for stalled player 2, got %d", predictor.calls)
	}

	// Verify history entries written for both players with correct Predicted/Confidence metadata.
	bh1, ok := srv.BroadcastHistory(1)
	if !ok {
		t.Fatalf("missing broadcast history for player 1")
	}
	if bh1.Cap() != 90 {
		t.Fatalf("30 Hz 3000 ms history cap = %d, want 90", bh1.Cap())
	}
	e1, ok := bh1.At(0)
	if !ok || e1.Predicted || e1.Confidence != 1.0 {
		t.Fatalf("player 1 tick 0 history = (%+v, %v), want real input conf=1.0", e1, ok)
	}
	if e1.State.Vel.Z <= 0 {
		t.Fatalf("player 1 should have moved forward (+Z), got Vel=%+v", e1.State.Vel)
	}

	bh2, ok := srv.BroadcastHistory(2)
	if !ok {
		t.Fatalf("missing broadcast history for player 2")
	}
	e2, ok := bh2.At(0)
	if !ok || !e2.Predicted || e2.Confidence != 0.75 {
		t.Fatalf("player 2 tick 0 history = (%+v, %v), want predicted conf=0.75", e2, ok)
	}
	if e2.State.Vel.X <= 0 {
		t.Fatalf("player 2 should have stepped with synthesized +X input, got Vel=%+v", e2.State.Vel)
	}

	// Verify AOI & Snapshot assembly delivered to Egress.
	if len(egress.batches) != 1 || len(egress.batches[0]) != 2 {
		t.Fatalf("expected 1 egress batch with 2 recipient snapshots, got %+v", egress.batches)
	}
	snap1 := egress.batches[0][0]
	snap2 := egress.batches[0][1]
	if snap1.Recipient != 1 || len(snap1.Entities) != 2 {
		t.Fatalf("player 1 snapshot = %+v, want 2 AOI entities", snap1)
	}
	if snap2.Recipient != 2 || len(snap2.Entities) != 1 || snap2.Entities[0].PlayerID != 2 {
		t.Fatalf("player 2 snapshot = %+v, want only entity 2", snap2)
	}

	// Tick 1: deliver a late input for tick 0 from player 2; reconciler must receive it.
	srv.EnqueueInput(2, protocol.InputCmd{ClientTick: 0, MoveZ: -1.0})
	srv.Tick()
	if len(reconciler.received) != 2 || len(reconciler.received[1]) != 1 {
		t.Fatalf("expected 1 late input routed to reconciler on tick 1, got %+v", reconciler.received)
	}
	if reconciler.received[1][0].PlayerID != 2 || reconciler.received[1][0].Cmd.ClientTick != 0 {
		t.Fatalf("unexpected late input routed: %+v", reconciler.received[1][0])
	}
	if len(egress.batches[1][0].Corrections) != 1 {
		t.Fatalf("expected correction hint propagated into tick 1 snapshot")
	}
}

func TestServerFixedTimestepAccumulatorAcrossTickRates(t *testing.T) {
	for _, hz := range []int{20, 30, 60} {
		srv, err := NewServer(ServerConfig{TickRate: hz})
		if err != nil {
			t.Fatalf("%d Hz NewServer failed: %v", hz, err)
		}

		// Advancing 2.5 tick intervals must run exactly 2 ticks and retain 0.5 remainder.
		interval := srv.TickInterval()
		ran := srv.Advance(interval*2 + interval/2)
		if ran != 2 || srv.CurrentTick() != 2 {
			t.Fatalf("%d Hz Advance(2.5 dt) ran %d ticks (current=%d), want 2", hz, ran, srv.CurrentTick())
		}

		// Advancing another 0.5 tick interval completes the 3rd tick.
		ran = srv.Advance(interval - interval/2)
		if ran != 1 || srv.CurrentTick() != 3 {
			t.Fatalf("%d Hz Advance(+0.5 dt) ran %d ticks (current=%d), want 1 (total 3)", hz, ran, srv.CurrentTick())
		}

		// Spiral-of-death cap limits catch-up ticks per Advance call.
		ran = srv.Advance(interval * 100)
		if ran != defaultMaxCatchUpTicks {
			t.Fatalf("%d Hz Advance(100 dt) ran %d ticks, want cap %d", hz, ran, defaultMaxCatchUpTicks)
		}
	}
}

func TestServerRunStopsOnContextCancel(t *testing.T) {
	srv, err := NewServer(ServerConfig{TickRate: 60})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	srv.Run(ctx)
	if srv.CurrentTick() == 0 {
		t.Fatalf("expected at least one tick during 60ms run at 60 Hz")
	}
}

func TestServerHistoryEntryIsPointerFree(t *testing.T) {
	typ := reflect.TypeOf(HistoryEntry{})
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
			t.Fatalf("HistoryEntry contains non-value kind %s (%s)", rt.Kind(), rt)
		}
	}
	walk(typ)
}

func BenchmarkServerTick200Players(b *testing.B) {
	srv, err := NewServer(ServerConfig{
		TickRate: 30,
		World:    NewToyWorld(),
	})
	if err != nil {
		b.Fatalf("NewServer failed: %v", err)
	}
	for i := range 200 {
		srv.AddPlayer(protocol.PlayerID(i+1), protocol.PlayerState{
			Pos:      protocol.Vec3{X: float32(i%10) - 5, Y: 0, Z: float32(i/10) - 10},
			Grounded: true,
		})
	}

	b.ReportAllocs()
	for b.Loop() {
		tick := srv.CurrentTick()
		for i := range 200 {
			srv.EnqueueInput(protocol.PlayerID(i+1), protocol.InputCmd{
				ClientTick: tick,
				MoveZ:      1.0,
			})
		}
		srv.Tick()
	}
}
