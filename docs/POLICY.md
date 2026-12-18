# Policy & Success Criteria (Phase 0)

This document defines the behavioral rules, authority boundaries, and numeric
pass/fail targets that govern every subsequent phase of `br-netcode`. See
[ROADMAP.md](ROADMAP.md) for the full phased implementation plan.

All thresholds are configurable at runtime and expressed in physical units
(milliseconds, meters, m/s) so policies remain consistent across supported
server tick rates.

---

## 1. Tick Rate & Time Conversion

| Parameter | Default | Supported / Tested Values | Notes |
| --- | --- | --- | --- |
| `TickRate` | `30 Hz` | `20 Hz`, `30 Hz`, `60 Hz` | Fixed server simulation rate (`dt = 1 / TickRate`). |
| `SnapshotRate` | `30 Hz` (matches `TickRate`) | `20 Hz`, `30 Hz`, `60 Hz` | Decoupleable in Phase 9 via AOI tiers. |
| `HistoryDuration` | `3000 ms` | Configurable (`≥ 2 × maxRewind + 1000 ms`) | Ring buffer slots per player = `ceil(HistoryDuration * TickRate / 1000)` (60 / 90 / 180 slots at 20 / 30 / 60 Hz). |

Time-to-tick conversions use integer tick counts derived from the configured
tick rate:

* **Allowance / budget ceilings** (`maxRewind`, `maxShooterRewind`):
  `ticks = floor(ms * TickRate / 1000)` so a configured limit is never silently
  exceeded due to rounding.
* **Buffer capacities & timeouts** (`HistoryDuration`, `disconnectThreshold`):
  `ticks = ceil(ms * TickRate / 1000)` so storage and grace windows are never
  shortened.

---

## 2. Reference Movement Scale

Numeric error and smoothing targets below are anchored to these baseline
character movement parameters (2.5D/3D world with X/Z horizontal plane and Y-up):

| Movement Property | Default Value |
| --- | --- |
| Walk speed | `4.5 m/s` |
| Sprint speed | `6.5 m/s` |
| Crouch speed | `2.5 m/s` |
| Ground acceleration | `35.0 m/s²` |
| Ground friction deceleration | `28.0 m/s²` |
| Air acceleration | `10.0 m/s²` |
| Gravity | `-18.0 m/s²` |
| Jump initial vertical velocity | `5.5 m/s` |
| Player collider half-width (X, Z) | `0.35 m` (`0.70 m` diameter) |
| Player collider height (standing / crouched) | `1.80 m` / `1.10 m` |

---

## 3. Authority & Extrapolation Policy

**Who extrapolates:**

* **Server:** Sole authority for extrapolating stalled players. When a player's
  input buffer runs dry past their jitter-adapted stall threshold, the server
  synthesizes inputs from recent movement history and advances that player
  through the exact same pure `Step(state, input, dt)` function used for real
  inputs.
* **Observers (remote clients):** **Never extrapolate.** Observers strictly
  interpolate between received server snapshots with a render delay of
  `2 × snapshotInterval + jitterMargin`. Because the server keeps emitting
  predicted states for stalled players, observers continue interpolating
  smoothly without stalling or inventing conflicting guesses.
* **Owning client (Phase 6):** Runs local client-side prediction through
  `Step(state, input, dt)` and reconciles against authoritative server acks
  using a separate visual-only offset decay.

### Stall Stages & Confidence Decay

Every replicated entity state in a snapshot carries:

* `Predicted` (`bool` flag bit): `true` if the tick was simulated from a
  synthesized input, `false` if driven by a validated client `InputCmd`.
* `Confidence` (`float32` in `[0.0, 1.0]`, quantized to `uint8` `0..255` on the
  wire): `1.0` when driven by real input; decays monotonically with consecutive
  stall duration:

| Stall Stage | Stall Duration | Server Prediction Behavior | Confidence Range |
| --- | --- | --- | --- |
| **Nominal** | `0 ms` (real input) | Apply validated client `InputCmd` | `1.00` |
| **Short** | `> 0 ms` to `250 ms` | Full prediction via active predictor strategy through `Step()` | `1.00 → 0.50` (linear decay) |
| **Medium** | `250 ms` to `maxRewind` (`500 ms`) | Decay horizontal move axes toward zero; preserve gravity, grounding, and collision | `0.50 → 0.15` (linear decay) |
| **Long (`Stale`)** | `> maxRewind` to `disconnectThreshold` (`5000 ms`) | Stop predicting; hold zero horizontal input (gravity/collision still enforced); mark entity `Stale` | `0.00` |
| **Disconnected** | `> disconnectThreshold` (`5000 ms`) | Close or suspend gameplay control; trigger disconnect lifecycle | `0.00` |

*Note:* During Phase 4/5 experiments, `maxRewind` may be swept up to `1000 ms`
to measure tradeoffs, with the Medium stage stretching to `maxRewind`.

---

## 4. Late-Input Reconciliation Policy

When delayed client inputs arrive after the server has already simulated one or
more ticks with synthesized inputs:

1. **Bounded Rewind (`stallDuration ≤ maxRewind`, default `500 ms`):**
   * Rewind **only the stalled player** to the last tick simulated from a real
     input (`rewindStartTick`).
   * Replay the arriving real `InputCmd` sequence in tick order through
     `Step(state, input, dt)` up to the current server tick.
   * Validate every replayed step against physical invariants:
     * Speed caps (standing/crouching/sprinting/falling bounds).
     * Acceleration and turn-rate legality.
     * World AABB collision (no wall penetration or corner tunneling).
     * Stance and grounded state legality.
   * Inputs that violate invariants are **clamped** to the nearest legal state
     and emit a structured audit event (`ReconcileClampEvent`).
   * Write the corrected states into the player's **authoritative history** and
     update the player's live simulation state.
   * Emit a correction hint in the next snapshot:
     `{PlayerID, FromTick, ErrorMagnitude, StrategyHint}`.

2. **Beyond `maxRewind` (`stallDuration > 500 ms`):**
   * Discard the late inputs completely.
   * Do **not** rewind or replay.
   * Issue a hard authoritative state correction to the owning client so their
     local prediction snaps/resyncs to the server's current state.

3. **Irreversible World Events:**
   * World events that have already resolved on the server — including damage,
     eliminations, item pickups, zone/storm damage ticks, and world state
     transitions — are **never undone** by late-input reconciliation.
   * If a player was eliminated during a stall, late inputs for ticks after
     elimination are discarded.

4. **Anti-Abuse Rewind Budget:**
   * Each player has a rolling rewind budget of **`1000 ms` per `10 s` window**
     (configurable).
   * Once exhausted, further late inputs are treated as exceeding `maxRewind`
     (discarded + hard-corrected) until budget replenishes, preventing players
     from chaining repeated 450 ms stalls ("lag switching").

### Observer Correction Strategy Hints

The server annotates corrections with a `StrategyHint` (evaluated head-to-head
in Phase 5):

| Error Magnitude (`‖pos_auth - pos_broadcast‖`) | Default `StrategyHint` |
| --- | --- |
| `< 0.05 m` | `None` (within noise floor; ignore) |
| `0.05 m – 2.50 m` (legal path) | `Smooth` (critically damped visual spring or 1.3–1.5× catch-up replay) |
| `> 2.50 m` or after a clamped illegal move | `Snap` (immediate visual correction) |

---

## 5. Dual Histories & Hit-Registration Policy

Every player maintains two tick-indexed histories of equal capacity:

* **Broadcast History:** What the server actually transmitted to observers on
  each tick (including predicted segments). Immutable once broadcast.
* **Authoritative History:** The server's best-known real trajectory, updated
  when bounded late-input replay succeeds.

### Combat Rules

1. **No Immunity While Stalled (Target Stalled):**
   * `SampleForHitCheck(tick, targetID)` **always reads the Broadcast History**
     (what the shooter saw on their screen at their compensated tick).
   * A stalled player can be hit and eliminated at their broadcast position on
     every live tick — zero exploitable immunity windows.
   * Late inputs arriving after damage or elimination **never undo** that
     damage or death.

2. **Shooter Favor-the-Shooter Rewind Limit:**
   * A shooter's hit check may rewind targets by at most
     `maxShooterRewind = 200 ms` behind the current server tick.
   * Any shot whose target evaluation tick is older than
     `currentTick - maxShooterRewindTicks` is **rejected**.

3. **Stalled Shooter Late Shots:**
   * Late fire/attack inputs from a stalled player are **subject to
     `maxShooterRewind` (`200 ms`)** and **rejected** if:
     * The input is older than `200 ms`, OR
     * The shooter's confidence at the time of the tick was `< 0.50` (Medium or
       Long stall), OR
     * The shooter had already been eliminated on the server before the late
       shot arrived.
   * This prevents a player from stalling behind cover, peeking locally, firing,
     and bursting late shots onto the server.

4. **Low-Confidence Target Hit Handling:**
   * Target confidence `≥ 0.50` (real input or Short stall): hit accepted,
     normal accounting.
   * Target confidence `< 0.50` (Medium or `Stale`): hit is still **accepted**
     against broadcast history (preserving zero immunity) and **flagged** with
     `LowConfidenceHit` (and `StaleTargetHit` if `confidence == 0.0`) so Phase 7
     and Phase 10 telemetry can audit `false_hit_rate` against authoritative
     history.

---

## 6. Numeric Success Criteria (Test Gates)

Automated scenario tests (introduced in Phase 2, baselined in Phase 3, and
gated through Phases 4–10) must pass every target below.

### Standard Stall Scenario Profile

Unless noted otherwise, stall gates are evaluated over a **500 ms burst packet
loss** (`100%` uplink drop for `500 ms`, `50 ms` base RTT, `10 ms` jitter) with
bots executing mixed movement (sprinting, strafing, turning, and navigating
around wall corners) at `30 Hz` (and verified at `20 Hz` and `60 Hz`).

### Smoothness & Accuracy Gates

| Metric | Scenario | Pass Target | Measurement Definition |
| --- | --- | --- | --- |
| **Observer velocity discontinuity** | 500 ms burst loss | **`< 2.0 m/s`** | Maximum single-frame `‖v_rendered(t) - v_rendered(t-1)‖` across observers during stall and correction (excluding deliberate `Snap` events > `2.5 m`). |
| **Correction settle time** | 500 ms burst loss (error ≤ `2.5 m`) | **`≤ 200 ms`** | Elapsed time from observer receiving correction until `‖pos_rendered - pos_auth_interp‖ ≤ 0.05 m` for 3 consecutive ticks. |
| **Position error (p95)** | 250 ms burst loss | **`< 0.50 m`** | 95th percentile of `‖pos_broadcast - pos_true‖` at stall end across all bot movement patterns. |
| **Observer jerk (RMS)** | 500 ms burst loss | **`≤ 50%` of Phase 3 baseline** | RMS of discrete 3rd derivative of observer-rendered position ($\text{m/s}^3$) over `[stallStart, stallEnd + 500 ms]` vs. Phase 3 freeze-and-snap baseline. |
| **Observer jerk (p99)** | 500 ms burst loss | **`≤ 40%` of Phase 3 baseline** | 99th percentile per-tick observer jerk over the same window vs. Phase 3 baseline. |
| **Wall-clipping frames** | 500 ms burst loss (near walls/corners) | **`0` frames** | Count of observer-rendered frames whose player collider intersects any solid world AABB during smoothing/catch-up. |

### Fairness & Anti-Exploit Gates

| Metric | Scenario | Pass Target | Measurement Definition |
| --- | --- | --- | --- |
| **Exploitable immunity windows** | Any stall (`250–1500 ms`) or lag-switch | **`0` ticks** | Number of live ticks where a stalled target cannot be hit at its broadcast position. |
| **Late-input damage reversal** | Any stall | **`0` events** | Count of applied damage/elimination events undone by late-input replay. |
| **Lag-switch teleport / speed violation** | Repeated 400–800 ms bursts | **`0` violations** | Count of accepted replayed states exceeding max legal displacement or penetrating geometry. |
| **False hit rate** (Phase 7+) | 250 ms / 500 ms burst loss | **`< 5%` / `< 10%`** | Fraction of accepted hits on broadcast history that would miss against authoritative history. |

### Performance & Scale Gates (Phases 1, 8, 9)

| Metric | Target | Notes |
| --- | --- | --- |
| Hot-path allocations (`Step`, `History.At`, `History.Range`, codec) | **`0 allocs/op`** | Gated via `go test -benchmem` from Phase 1 onward. |
| Server tick duration (p99, 200 players @ 30 Hz) | **`< 16.6 ms`** | Must stay under 50% of the `33.33 ms` tick budget. |
| GC pause (p99, 200 players) | **`< 2.0 ms`** | Value-typed hot paths + pooled buffers. |
| Downstream bandwidth per client (200 players) | **`< 40 KB/s`** | With AOI filtering and delta snapshots (Phase 9). |
| QUIC datagram payload ceiling | **`≤ 1200 B`** | MTU-safe datagram budget (Phase 8/9). |

---

## 7. Open Questions Deferred to Later Phases

The following choices do not block Phases 1–3 and will be settled with measured
data in their respective phases:

* **Best prediction strategy** (`Repeat`, `RepeatDecay`, `HistoryArc`): chosen
  empirically in Phase 4 against the Phase 3 baseline.
* **Best observer smoothing strategy** (`SpringOffset` vs. `CatchUpReplay`):
  chosen empirically in Phase 5 against wall-clipping and jerk gates.
* **QUIC congestion controller tuning vs. raw UDP fallback**: decided in Phase 8
  based on measured `send_rate_recovery_ms` and `sender_side_drops` after
  500–1500 ms burst outages.
