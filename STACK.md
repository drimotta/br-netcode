# Tech Stack

Technologies used in br-netcode and the reasons for each choice. See
[docs/ROADMAP.md](docs/ROADMAP.md) for the implementation plan.

## Language & Toolchain

| Item | Choice | Notes |
| --- | --- | --- |
| Language | Go 1.27.5 | As pinned in `go.mod`. |
| Module path | `software.drimotta.dev/br-netcode` | |
| Testing | Go standard `testing` package | TDD: tests come first. Benchmarks (`testing.B`, `-benchmem`) gate the allocation and tick-duration targets. |
| Profiling | `pprof`, `runtime/trace` | Concurrency and optimization work is driven by profiles, not assumptions. |

## Layout

* `src/`: all Go code, one package per concern: `protocol`, `sim`, `history`,
  `predict`, `reconcile`, `netsim`, `transport`, `viz`, `metrics`.
* `docs/`: supporting documents (roadmap, design and policy docs, reports).

## Networking

| Item | Choice | Notes |
| --- | --- | --- |
| Default transport | QUIC via [quic-go](https://github.com/quic-go/quic-go) | Unreliable datagrams (RFC 9221) for inputs and snapshots; one reliable stream per client for the handshake, resync and events. Gives connection migration and TLS 1.3. |
| Baseline transport | Raw UDP (`net.UDPConn`) | Kept as the comparison baseline, especially for recovery after outages. |
| Development transport | In-process network simulator (`netsim`) | Simulates latency, jitter, loss, burst outages, reordering, duplication. All three transports implement the same `Transport` interface. |
| OS-level network emulation | `tc netem` (Linux), `dnctl` / `pfctl` (macOS) | For real-socket test runs. |

**Known risk:** QUIC congestion control also applies to datagrams and may slow
recovery after burst outages. See Phase 8 of the roadmap; raw UDP remains a
fallback for real-time data if needed.

## Simulation

* Fixed-timestep server loop, 30 Hz default (configurable; tested at 20/30/60).
* One pure, shared movement function `Step(state, input, dt)` used by the
  server, predictor, replay and client prediction.
* Toy 2D/2.5D world of axis-aligned boxes; no external physics engine.
* Value-typed state and input structs (no pointers) with quantized or
  fixed-point wire encoding.

## Tooling Still To Decide

* **Visualizer:** Ebitengine or a browser canvas (served by a small Go HTTP
  server).
* **Metrics storage/format** for offline strategy comparison (e.g. CSV, Parquet
  or a time-series store).
* **Lint/format** beyond `gofmt` / `go vet` (e.g. `staticcheck`,
  `golangci-lint`).
* **Game-engine client support** (Unity/Unreal via msquic or quiche), if
  needed beyond Go bot clients.
