# Battle Royale Netcode Implementation Plan (Go)

**Goal:** Build a server-authoritative netcode engine in Go for battle royale games (100–200 players per match). Its focus is keeping players with bad connections smooth for everyone else: the server guesses a stalled player's movement from their recent history, and when the player's real inputs arrive late, the engine reconciles the real path with the guessed one without visible snapping and without opening fairness exploits.

**Core idea in one paragraph:** When a player's inputs stop arriving, the server keeps simulating them with synthesized inputs (based on their recent movement history) and marks those snapshots as `predicted`. Observers keep interpolating as normal, so they see continuous motion. When the late inputs arrive, the server rewinds that player only (within a bounded window), replays the real inputs, validates the result, and broadcasts a correction. Observers then smooth the correction visually. What observers saw is kept as its own history for fair hit registration.

**Engineering guardrails:**

* **One shared movement function:** `Step(state, input, dt) -> state` is pure and deterministic given quantized inputs, and is used by the server simulation, the predictor, the replay and client prediction.
* **Measure before optimizing:** start with a single-threaded simulation. Add sharding or parallelism only when profiling shows the tick budget is at risk.
* **Value types on hot paths:** `PlayerState`, `InputCmd` and history entries hold no pointers. This is cheap to do from the start and avoids pressure on Go's garbage collector.
* **Test against a simulated network first:** every feature is built and measured against the in-process network simulator before real UDP exists.

---

## Phase 0: Policy & Success Criteria (design doc)

*Decide the rules that every later phase depends on.*

* [ ] **Late-input policy:** bounded rewind and re-simulate for stalls ≤ `maxRewind` (start at 500 ms); discard and hard-correct beyond that. World events that already happened (damage, pickups, zone ticks) are never undone.
* [ ] **Who extrapolates:** the server extrapolates stalled players; observers only interpolate. Snapshots carry a per-entity `predicted` flag and a confidence value.
* [ ] **Hit-registration policy:** a stalled player can be hit at their *broadcast* position (no immunity while stalled). Their late inputs cannot undo damage they took. Their late shots are subject to the normal favor-the-shooter limit (~200 ms) or rejected.
* [ ] **Tick rate:** configurable, 30 Hz default (also test at 20 and 60).
* [ ] **Numeric targets** (the things tests must pass), e.g. for a 500 ms burst loss:
  * [ ] observer-rendered velocity discontinuity < X m/s
  * [ ] corrections settle within 200 ms
  * [ ] p95 position error < 0.5 m for 250 ms stalls
  * [ ] observer jerk (rendered path) below baseline Y
  * [ ] zero exploitable windows where a stalled player can't be hit

## Phase 1: Core Simulation & Data Types

* [ ] Go packages: `protocol`, `sim`, `history`, `predict`, `reconcile`, `netsim`, `transport`, `viz`, `metrics`.
* [ ] Value-typed `PlayerState` (position, velocity, heading, grounded and stance flags) and `InputCmd` (move axes, look, buttons, client tick), stored quantized or fixed-point on the wire.
* [ ] Pure `Step(state, input, dt)` movement function with acceleration, friction, gravity and simple collision.
* [ ] Toy world: a 2D/2.5D map made of axis-aligned boxes, enough to create wall-corner cases.
* [ ] History ring buffer: fixed-size per player (e.g. 3 s × tick rate). Each slot records its tick so `At(tick)` can tell an overwritten or missing entry from a valid one. `Range(a, b)` returns up to two slices (wraparound) without allocating.
* [ ] Fixed-timestep server tick loop with this phase order:
  `Ingress → Late-input reconcile → Step (real or synthesized inputs) → History write → AOI → Snapshot → Egress`

## Phase 2: Test Setup — Network Simulator, Bots, Visualizer

*Built before any netcode, because every later phase is measured with it.*

* [ ] In-process simulated link with configurable latency, jitter, random loss, burst outages (300–1500 ms), reordering, duplication and RTT spikes. Scriptable (e.g. "player 7 goes dark at t=10 s for 800 ms").
* [ ] Headless bot clients with scripted and random-walk movement (strafing, turning, running around obstacles).
* [ ] Visualizer (Ebitengine or browser canvas) that overlays, per player, the **true path**, the **server path** (guessed segments highlighted), and **each observer's rendered path**. Scrub through ticks and replay recorded sessions.
* [ ] Metrics pipeline (`metrics` package) that records per-tick data to files for offline comparison of strategies.

## Phase 3: Baseline Netcode (no stall handling yet)

* [ ] Clock sync and tick alignment: clients estimate the server tick and tag each input with the tick it targets.
* [ ] Redundant inputs: every client packet carries its last N inputs (e.g. N = 5–10).
* [ ] Per-player input buffer on the server (target 1–3 ticks). Client simulation speeds up or slows down slightly to keep the buffer near its target size.
* [ ] Per-player RTT and jitter estimation.
* [ ] Snapshot interpolation on observers (render delay ≈ 2 snapshot intervals + jitter margin).
* [ ] **Baseline measurement:** run the Phase 0 scenarios with naive handling (freeze on stall, snap on resume) and record the numbers. Every later phase is compared against this.

## Phase 4: Stall Detection & Server-Side Prediction

* [ ] Stall detection: a player is stalled when their input buffer runs dry, with a threshold based on that player's measured jitter rather than a fixed value.
* [ ] Prediction strategies, all running through `Step()` and all interchangeable for A/B comparison:
  * [ ] **Repeat last input** (baseline industry approach)
  * [ ] **Repeat with decay:** movement input fades toward zero over a configurable curve
  * [ ] **History-informed:** estimate turn rate and strafe pattern from the last 200–500 ms of history and continue the arc
* [ ] Stall stages:
  * [ ] **Short** (up to ~250 ms): full prediction
  * [ ] **Medium** (~250–1000 ms): decay toward a stop, gravity and grounding kept
  * [ ] **Long** (> `maxRewind`): mark `Stale`, hold position, stop predicting; beyond a few seconds, `Disconnected`
* [ ] Snapshots carry `predicted` and confidence per entity.
* [ ] Compare strategies against the Phase 3 baseline on position error at resume and observer smoothness.

## Phase 5: Late-Input Reconciliation & Observer Smoothing

* [ ] Two histories per player:
  * [ ] **Broadcast history:** what observers were sent (including guesses)
  * [ ] **Authoritative history:** the corrected path after replay
* [ ] On late inputs within `maxRewind`: rewind the player to the start of the stall, replay the real inputs through `Step()`, validate (speed caps, collision, no passing through walls), write the authoritative history and set the corrected current state.
* [ ] Inputs that fail validation are clamped to the nearest legal state, and an audit event is emitted.
* [ ] Correction events in snapshots: `{playerID, fromTick, errorMagnitude, strategyHint}`.
* [ ] Observer smoothing strategies (compared head to head):
  * [ ] **Visual offset decay:** a critically damped spring, applied to the rendered position only
  * [ ] **Catch-up replay:** observers play the real corrected path at 1.3–1.5× speed until back in sync (follows real geometry, never cuts through walls)
  * [ ] **Snap** for errors above a threshold or after an illegal move
* [ ] Measure: settle time, peak visual velocity, number of wall-clipping frames, observer jerk.

## Phase 6: Owner-Client Prediction & Rollback

* [ ] Queue of unacknowledged inputs on the owning client, with local prediction through the same `Step()`.
* [ ] On server state for an acknowledged tick: compare, and if different, rewind and re-simulate the unacknowledged inputs.
* [ ] Separate simulation state from rendered transform; decay a visual-only error offset so the camera doesn't snap.
* [ ] The stalled player's own experience: what they see when their late inputs were accepted, partially clamped, or discarded.

## Phase 7: Combat Fairness & Lag Compensation

* [ ] `SampleForHitCheck(tick, playerID)`: reads the **broadcast history** (what the shooter saw).
* [ ] Shooter rewind limit (~200 ms) and enforcement of the Phase 0 hit policy.
* [ ] Flag or reject combat events that depend on low-confidence guessed positions, as defined in Phase 0.
* [ ] Lag-switch exploit tests: deliberate stalls must never give immunity or let a player teleport.
* [ ] Metric: `false_hit_rate` (hits that would be judged differently against the authoritative history).

## Phase 8: Real Transport (QUIC) & Sessions

*Default transport is QUIC via quic-go: unreliable datagrams (RFC 9221) for inputs and snapshots, one reliable stream for events. Raw UDP is kept as the comparison baseline.*

* [ ] `Transport` interface implemented by the in-process network simulator, raw UDP and QUIC, so every scenario runs unchanged on all three.
* [ ] **QUIC datagrams** (`EnableDatagrams`, `SendDatagram` / `ReceiveDatagram`) carry inputs and snapshots. Never use streams for them: a lost packet would hold up everything behind it.
* [ ] **One reliable QUIC stream per client** for the reconnect handshake, state resync and events (kill feed, match state).
* [ ] **Connection migration** (QUIC connection IDs) keeps sessions alive across address changes (Wi-Fi to mobile data, NAT rebinding). No custom session-ID scheme needed.
* [ ] TLS 1.3 from QUIC rejects spoofed or tampered packets; certificate handling for dev (self-signed) and deployment.
* [ ] Packet envelope inside each datagram: protocol version, tick, sequence, ack tick or ack bits, flags. Payloads must fit the QUIC datagram limit (~1200 B).
* [ ] QUIC idle timeout set longer than the `Disconnected` threshold, with keepalives, so the transport never closes a session the game still considers recoverable.
* [ ] **Congestion-control investigation (key risk):** measure how quickly QUIC's sending rate recovers after 500–1500 ms burst outages compared with raw UDP, and count datagrams dropped on the sender's side when the congestion window is full. Check whether quic-go allows tuning or replacing the congestion controller; if recovery is too slow, decide between tuning, a custom controller, or raw UDP for the real-time data.
* [ ] Raw UDP baseline: `net.UDPConn` with tuned socket buffers and one read goroutine feeding per-player input buffers.
* [ ] Same test scenarios over real sockets with OS-level network emulation (`tc netem` / `dnctl`), for both QUIC and raw UDP.
* [ ] Metrics: `send_rate_recovery_ms` after an outage, `sender_side_drops`, allocations per datagram (quic-go allocates a new `[]byte` for each received datagram).

## Phase 9: Scale — AOI, Compression, Bandwidth, Concurrency

* [ ] Uniform grid or spatial hash for AOI; replication tiers by distance or threat.
* [ ] Delta snapshots against each client's last acknowledged tick; MTU-safe (~1200 B) batching with pooled buffers.
* [ ] Per-client bandwidth budgets, prioritizing nearby threats and corrections.
* [ ] Profile at 200 bots; shard simulation and snapshot assembly across goroutines only if the tick budget requires it.
* [ ] Gate on: `p99 tick duration`, `allocs/tick`, `GC pause ms`, `bytes/client/s`.

## Phase 10: Soak Tests & Final Report

* [ ] Multi-minute soak tests with 100–200 bots under mixed network profiles (good, mobile, lossy, lag switch).
* [ ] Final gate on all Phase 0 targets plus: `max_error_m`, `snap_count`, `time_predicted_ratio`, `observer_jerk`, `false_hit_rate`.
* [ ] Write-up comparing prediction and smoothing strategies, with visualizer captures.
