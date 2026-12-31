# Engine design

This document fixes the architecture of the engine: how time advances, how the simulation stays
deterministic, where memory comes from, how work is scheduled, how the engine and the game meet,
and how frames reach the screen. It applies at every stage of the project, from the first prototype
to shipped games, and to every game built on the engine.

It complements `~/AGENTS.MD`, which governs code style: tiered abstractions, `Configure`/`Reset`,
usable zero values, slices over maps, no mutable globals, `[]byte` over `string` for variable data,
panics only for invariants the programmer controls, asynchronous `Start`/`Poll` APIs with blocking
wrappers built on a backoff. Nothing here repeats those rules; where a section builds on one, it says
so. If the two documents ever disagree, raise it and fix one of them; do not pick silently.

Most decisions below were taken after studying RecoilEngine, the C++ RTS engine behind Beyond All
Reason (BAR), which runs about ten thousand units at once at 30 simulation ticks per second. Each
section states the rule, why it exists, what Recoil does (its "precedent"), and where we deliberately
differ. Paths prefixed `Recoil:` are relative to the RecoilEngine repository and `BAR:` to the
Beyond-All-Reason repository; working copies live in `local/` and are not part of this repository.

Contents

1. Using and changing this document
2. Package tiers
3. Budgets and limits
4. The frame model
5. Sim and view
6. Determinism
7. Numbers: fixed point in the sim
8. Memory
9. Entities, handles and data
10. Scheduling and amortization
11. Spatial structures
12. Parallelism
13. Events, commands and scripts
14. Rendering
15. UI: kui
16. Assets and data
17. Networking, replays and saves
18. Profiling and testing
19. Where we optimize and where we stay simple
20. Managing complexity
21. Platform tiers
22. Checklist for a new subsystem
23. Glossary
24. Current choices

---

## 1. Using and changing this document

- Read the section that covers a subsystem before writing or reviewing code in it. Section 22 is the
  checklist every new subsystem answers before it is merged.
- A change to this document states what it buys and what it costs, in numbers when numbers exist:
  milliseconds per tick, bytes per entity, lines of code, platforms affected. Recoil's own rule for
  breaking changes is the model: "quantify the benefit concretely, not in the abstract"
  (`Recoil: coding-agents/BACKWARDS_COMPATIBILITY.md`).
- Delete rules that stop being true instead of adding exceptions on top of them.
- Sections 2 to 23 are rules for every project at every stage. Concrete choices the current code
  makes on top of them (encodings, algorithms, measured numbers, pending moves, known limits) go in
  section 24, each with the condition that would make us revisit it. A choice that proves to be a
  lasting rule moves up into the body.

## 2. Package tiers

The engine is split the way kui is (section 15):

| Tier | Holds | Allocates | Depends on |
|---|---|---|---|
| Leaf packages (`fix`, `rng`, `render/raster`, `profile`, `physics` and its packages) | One number family, algorithm or body of physical laws over caller-owned memory, with no engine types | Never | Standard library, lower leaf packages |
| Root package | Vocabulary only: handles, commands, events, the draw list, HAL and runtime interfaces, the error enum | Never | Standard library, leaf packages, geometry |
| Heapless implementations (a `*2go`-style package; `lockstep`, `arena`, `grid`, `audio/mix`, `audio/synth`, `ui`) | Small, obviously correct implementations of the root interfaces: queues, grids, pools, the reference layout of buffers | Never after `Configure` | Root |
| Runtime packages (`render/rendersoft`, `ui/uisoft`) | The full engine: sim, view, renderer front end, scheduler | Never after `Configure` | Root, heapless tier |
| Tools (`lockstep/audit`, `lockstep/locksteptest`) | What reads sim state by its type: layout checks, diffs, log replay, test twins | Freely; they use reflection | Any tier above |
| `bindings` module (separate `go.mod`) | Adapters to third parties: wgpu-native, browser WebGPU, GLFW, DOM, oto, Web Audio, TinyGo display and input drivers | As the third party does | Root, the third party |

Rules:

- The core module builds with no cgo, under both gc and TinyGo. Only `bindings` touches cgo or
  platform SDKs, the way pute keeps its WebGPU backend in its own module.
- The core module's only dependencies are our own pure-Go libraries:
  - kui (UI, section 15), its root package only: the game picks kui's implementations;
  - geometry (`github.com/soypat/geometry`, float math), with its one dependency, `chewxy/math32`;
  - intrusive (`github.com/soypat/intrusive`, the LAOT arena of section 9), which has none.

  All of them build and pass their tests under TinyGo. A new dependency must too, and must state its
  cost (section 1). intrusive's cost is in section 24.
- Each tier is testable alone, from the bottom up (AGENTS.MD tiers). A heapless implementation is
  the reference that fancier ones are fuzzed against.
- Leaf packages sit below every tier, like lneto's protocol packages: anything may import them, and
  they import only other leaf packages, without cycles (`physics` builds on `fix`;
  `physics/materialconst` and `physics/ballistic` on both). Fixed-point numbers live in `fix`, not
  in the root package.
- Errors are `inductance.Error`, a small `uint8` enum of constants named by a `stringer` table, so
  they never allocate, as in kui and lneto: `ErrConfig`, `ErrCapacity`, `ErrBound`, `ErrFormat`,
  `ErrVersion`, `ErrChecksum`, and more as subsystems need them. Leaf packages keep their own
  errors, as they import nothing above the leaves.
- Tools run in tests, on servers and offline, never inside a tick or a frame, and only on desktop
  targets: TinyGo's reflection is partial.

## 3. Budgets and limits

**Rule: numbers come first.** Every subsystem states its budget before it is built: worst-case time
per tick or frame at the design point, and bytes per element times configured capacity.

Design points the engine is shaped around (not promises to any particular game):

| Class | Scale | Tick | Memory |
|---|---|---|---|
| Desktop | Recoil scale: ~10k entities including buildings, of which ~40% move; a few ×10k projectiles | 30 Hz, draw as fast as the display allows | GBs available, budgeted anyway |
| Web | Desktop scale minus threads (Go on wasm is single-threaded) | 30 Hz | Hundreds of MB |
| MCU | A few thousand entities; intrusive's example fits 2500 entities in 140 kB | 30 Hz or lower, configurable | 256 KiB to a few MiB |

Rules:

- **A tick's worst case at the design point fits in half the tick period.** Draw and catch-up need
  the rest (section 4).
- **Limits derive from encodings.** Choose ID and field widths first, then derive maxima from them.
  Recoil's maxima follow from its wire format: unit and feature IDs together must fit 16 bits,
  team IDs fit 8 (`Recoil: rts/Sim/Misc/GlobalConstants.h`).
- **Capacity is configured, never discovered.** Every pool, list and buffer gets its size from
  `Configure`, within the encoding's maximum. Running out is a reported condition (section 8), not a
  reason to grow.
- A sizing tool prints what a configuration costs before anything runs, like pute's `samsize`. Reading
  `main.go` and that output must explain every byte the engine holds.
- **Every loop has a bound, of one of four kinds.** A loop whose header does not show its bound
  names it in a comment where the loop starts:
  - *Counted*: a range over data, or a variable that moves at least one step toward a fixed end. A
    halving search and a shrinking interval count. Nothing more is needed.
  - *Proven*: the loop ends because of an argument about its data, such as a sum that drops every
    step. The comment states the argument and its bound. The loop runs `for range bound` and
    returns an error when the bound runs out, so a broken proof surfaces as an error instead of a
    hang. Example: `render.Builder`'s merge split, bounded by the sum of its windows' bit
    lengths, returns `inductance.ErrBound`.
  - *Paced from outside*: wall time, the network or input decides how often it runs. It gets a
    budget; what exceeds it is dropped and counted (section 8). Example: a frame runs at most a
    few ticks of catch-up after a stall, and the rest are dropped and counted.
  - *Lifetime*: runs until its owner stops it, such as a worker or a main loop. Its idle waits go
    through a backoff, never an unbounded spin. Recoil's caller waiting on a task group spins for
    500 ms at most, then wakes the workers again "to avoid a hang" and goes on waiting
    (`Recoil: rts/System/Threading/ThreadPool.cpp`).

## 4. The frame model

**Rule: the simulation advances in fixed ticks; drawing runs as often as it can; both run serially
on one thread.** Parallelism happens inside phases, never between sim and draw.

```
host loop (owned by the platform: desktop loop, browser animation frame, MCU super loop)
├── drain platform input (kui events) into the engine
├── engine.Step(now, input)
│   ├── for each tick due by `now` (0..N, capped by the catch-up budget):
│   │       sim.Tick(commands scheduled for that tick)
│   └── view.Update(alpha)   // interpolation, culling, UI step; alpha in [0,1)
└── render: build the draw list, submit without blocking, poll earlier submissions
```

- Zero, one or many ticks run per frame. When the engine falls behind it runs pending ticks in a
  burst, but a burst is capped so a frame is always drawn. Recoil caps sim catch-up near 500 ms per
  iteration so draw never starves (`Recoil: coding-agents/ENGINE_PERFORMANCE.md`,
  `rts/Net/NetCommands.cpp`).
- `lockstep.Pacer` counts the ticks due. They fall at exact multiples of a second divided by the
  rate, so 60 Hz does not drift; one call gives at most `burst`; and more than `lag` behind, it
  starts again from now and counts what it skipped. Recoil's server caps the time elapsed at 200 ms
  a pass and drops the rest (`Recoil: rts/Net/GameServer.cpp`, `CreateNewFrame`).
- **Push-driven, host-owned loop.** The engine has no hidden loop, goroutine or timer. Time enters
  only as the `now` argument to `Step`, so a test, a replay, a server or a microcontroller drive the
  same code. This is kui's `Scene.Step(now, events)` applied to the whole engine.
- **Interpolation.** The sim keeps each moving entity's previous and current transform. The view
  draws `mix(prev, curr, alpha)`, accepting one tick of visual latency for smooth motion at any frame
  rate (`Recoil: rts/Sim/Objects/WorldObject.h`, `preFrameTra`). Smooth `alpha` so frames that land
  just after a tick do not repeat the previous image (Recoil documents this artifact in
  `rts/Game/Game.cpp`). `Pacer.Alpha(now)` gives `alpha` from the pacer's own tick length, so a
  game does not keep the rate and speed a second time to work it out.
- **Speed factor and pause** scale how many ticks are due per second. Game time never reads the wall
  clock directly. `Pacer.SetSpeed` sets them, in thousandths: 0 pauses, and after a pause the next
  tick is due when play resumes, so a pause makes no burst. A peer drains a backlog of the host's
  ticks with a speed above 1000. Who slows the game for whom is the game's (section 17).
- **Headless** is the same loop without `view.Update` and render: servers, tests, replay benchmarks
  and MCU builds without a display.
- **GPU work never blocks the loop.** Submission returns at once; completion is polled. Blocking
  wrappers exist for tools and wait with a `lneto.BackoffStrategy`-shaped backoff, as pute's
  `backend.DefaultBackoff` does.

## 5. Sim and view

**Rule: the engine is two worlds with a one-way flow between them.**

| | Sim | View |
|---|---|---|
| Owns | The truth: entities, economy, AI state, scripts' state | Interpolated transforms, culling results, effects, UI, audio, camera |
| Rate | Fixed ticks | Every frame |
| Numbers | Fixed point (section 7) | `float32` |
| Determinism | Bit-identical on every peer | Not required |
| May read | Only sim state and the tick's commands | Sim state (read-only, between ticks) and local input |
| Writes to the other | Events, kept beside its state, that the view reads after each tick (13.1) | Commands only |
| RNG | Synced, seeded, part of sim state | Separate, unsynced |
| Threads | Gather/apply only (section 12) | Free, as long as there are no races |

Rules:

- **A tick's input is the only way into the sim.** It is one value, made by the host: the control
  each seat holds and the commands given before the tick (section 13.2). Local UI, AI players, the
  network, replays and tests all produce it the same way. There is no second path.
- **Contexts are typed.** Sim code receives a sim context that offers deterministic queries,
  fixed-point math and the synced RNG. View code receives a read-only view context. The type system
  enforces what Recoil enforces by running separate Lua states for synced and unsynced code.
- **Hidden information is filtered at the view edge.** View queries return only what the local
  player may know (line of sight, radar). In a lockstep game every client holds the full state, so
  this filter keeps honest UI honest; it does not stop a modified client. BAR's rule is the same:
  unsynced code must check visibility before showing anything (`BAR: AGENTS.md`).
- **Commands are untrusted input.** They are validated when they enter the sim (sender, format,
  ranges, ownership) and invalid ones are dropped and counted. They never panic (AGENTS.MD). BAR
  treats every `RecvLuaMsg` as hostile for the same reason.
- **Effects that do not feed back into the sim are view.** Recoil splits projectiles into synced ones
  (they can change sim state) and unsynced ones (purely visual), and only the unsynced ones run on
  worker threads (`Recoil: rts/Sim/Projectiles/ProjectileHandler.h`). Decide which side each thing is
  on when it is designed.

### 5.1 Sound

**Rule: sound is view. A frame's commands go in a flat list to a player, and nobody waits.** Package
`audio` is to sound what `render` is to drawing: the vocabulary that games and backends share.

```
game view ── audio.List ──Submit──▶ audio.Player
                                    ├─ soundweb.Player: Web Audio nodes, the browser mixes
                                    └─ mix.Player: queue, then mix.Mixer
                                          └─ mix.Output: soundoto (desktop and browsers); I2S later
audio.Source (samples) ──Load──▶ audio.Player
```

- **Commands are data, in batches.** `audio.Cmd` is 36 bytes without pointers: play, loop, set, stop,
  bus gain, bus low-pass, room. A frame costs a player two interface calls, however many sounds it has.
- **The game names voices.** A command reaches a playing sound by a `Key` the game chose, so nothing
  has to come back from the audio thread. Loops are immediate mode: say every frame what should be
  heard, and a loop that lost its voice comes back by itself.
- **The audio thread never waits for the game, nor the game for it.** Between them is a lock-free
  queue with one writer and one reader. A full queue takes part of a batch and `List.Flush` keeps
  the rest; a full list drops and counts.
- **Voices are fixed, and priority decides.** When they run out, one that is fading out gives way,
  then the lowest priority, then the quietest. If all outrank the new sound it is refused. Both are
  counted in `Stats`. Recoil picks among its fixed sources by priority too
  (`Recoil: rts/System/Sound/OpenAL/AudioChannel.cpp`).
- **Samples are a `Source`**, as a certificate chain is an interface in lcrypto: copying out always
  works, and a view only if they are addressable. `Clip` is memory or flash; `Stream` reads ahead
  from an `io.ReaderAt` when the host polls it. Compressed formats will be sources as well. A
  source is read in order, without blocking.
- **Integers per sample.** Commands carry floats, as all of the view does; the Go mixer converts
  them once per command and mixes in integers, for processors without an FPU.
- **Nothing clicks.** Every change of gain is a ramp of at least 64 frames, and the sum goes
  through a limiter that bends and never wraps. Only a voice cut to make room stops at once.
- **Every buffer has one owner, and loans end at known calls.** Whoever makes a buffer owns it:

  | Memory | Owner | Lent to | Until |
  |---|---|---|---|
  | Command buffer | Game | `List` | `List.Reset` replaces it. `Submit` copies |
  | `Source` and its samples | Game | Player, by `Load` | Something else is loaded in the slot and `Loading` returns false, or `Configure`. `soundweb` lets go once it has copied them |
  | Ring and `io.ReaderAt` of a stream | Game | `Stream` | It is configured again |
  | Voices, sound table, queue | `mix.Player` | Nobody | `Configure` reuses them if their sizes stay |
  | Mix and scratch buffers | `mix.Mixer`, as arrays inside it | Nobody | It goes |
  | Frames on their way to the device | The output | `ReadFrames`, for the call | The call returns |

  The audio thread reads samples without locks. That is safe because it swaps sounds itself, when
  it meets the load among the commands, and an output that has returned from `Stop` reads no more.
- **Sounds load while others play.** A load takes effect in order with the commands around it, so
  music goes on while a level's sounds are made. `Loading` tells when replaced samples may be
  reused, which matters where RAM is reused rather than collected.
- **Players may sound a little different.** Sound is not deterministic across backends, and the sim
  neither knows nor waits for what is heard.

## 6. Determinism

**Rule: the sim is lockstep-ready from the first line.** Given the same initial state and command
stream, every build on every platform produces bit-identical sim state at every tick.

What that buys: replays and network play are command logs; bandwidth does not grow with entity count;
tests compare one checksum at tick N; desyncs are detected the tick they happen; snapshots are byte
copies (section 17).

What it requires:

- **Fixed-point numbers in sim state and sim math** (section 7).
- **A synced PRNG** whose state is sim state, separate from the view's RNG. Recoil uses PCG32 for
  both, as separate instances (`Recoil: rts/System/GlobalRNG.h`).
- **Ordered iteration only.** Arrays in slot order. No maps (already an AGENTS.MD rule), never order
  by pointer address. Recoil has to carry a `sync_id` on every object just to order sets of pointers
  deterministically (`Recoil: rts/System/Object.h`); generational indices avoid the problem.
- **Deterministic allocation order.** The same sequence of creates and deletes yields the same slots.
  The LAOT's LIFO freelist does.
- **Parallel work as gather/apply** (section 12): results never depend on scheduling or worker count.
- **No wall clock, no local state** (player, camera, selection, config) in the sim.
- **Budgets in deterministic units.** A script's budget is counted in instructions, never in time.

Go hazards that break determinism, all banned in sim code:

| Hazard | Why |
|---|---|
| Map iteration | Randomized order |
| `select` with several ready cases | Random choice |
| Goroutines without strict handoff | Scheduling order |
| `time.Now`, `math/rand` global source | Local, unseeded |
| Float arithmetic | The spec lets the compiler fuse `x*y+z` into an FMA unless written `float32(x*y)+z` (gc fuses on arm64 and others); some `math` functions have per-architecture assembly; TinyGo is another compiler |
| Float to int conversion of out-of-range values | Implementation dependent: clamp first |
| Sorting with equal keys and an unstable sort | Use unique keys or a stable sort |
| Hashing structs with padding | Padding bytes are not guaranteed: state is plain (section 8), which `audit.Plain` checks |

Tooling:

- **A checksum every tick** over sim state (`lockstep.Sum` over its words), kept in a ring of the
  last N ticks (`lockstep.Ring`). Peers exchange them every few ticks (Recoil:
  `NETMSG_SYNCRESPONSE`); a mismatch stops the game and dumps state.
- **A twin instead of a sync history.** `locksteptest.Twin` steps a sim and a fresh twin, loaded
  from a byte copy of its state, on the same input. It compares the sums every tick, and loads a
  new twin every few ticks, as a peer that joins late would be. At the first mismatch, `audit.Diff`
  of the two states names the fields that differ. Recoil's sync checker keeps a running checksum of
  every synced assignment (`Recoil: rts/System/Sync/SyncChecker.h`) because its state is not plain
  bytes; ours is, so the diff says what diverged without logging every assignment.
- **Replays check themselves; there are no golden files.** A log carries the sums recorded at play
  time (section 17), and replaying it with `audit.Replay` checks every one. Tests generate their
  games from seeded input rather than storing them, and compare targets with each other rather
  than with a stored file: the same seeded game must end in the same sum under amd64, 386, wasm
  and TinyGo.

## 7. Numbers: fixed point in the sim

**Rule: sim state and sim math use one concrete fixed-point type family. Floats are used freely
everywhere else.**

Canonical types (a project may add per-quantity types; each documents its unit and range):

```go
package fix

// Q is a signed scalar with 16 fractional bits: range ±32768, step 1/65536.
// + - < == are native; Mul and Div are methods because they need a shift.
type Q int32

// Wide has 32 fractional bits: the exact product of two Q. Accumulate products in it and
// compare squared distances without rounding.
type Wide int64

// Angle is a binary angle: 65536 units per turn. Wraps for free, exact, table-friendly.
type Angle uint16
```

- `Sqrt`, trigonometry (lookup tables indexed by `Angle`, generated once and committed so that no
  float runs at init), `Atan2` and vector types live in the leaf package `fix`, tested against
  `float64` and exact integer references.
- **Rounding is to nearest, ties away from zero**, so results are mirror symmetric:
  `(-a).Mul(b) == -(a.Mul(b))`, `Atan2(-y, x) == -Atan2(y, x)`. Mirrored maps then play out the same
  for both sides. Round-half-up would cost one add less and break that.
- Builds with `-tags fixcheck` panic on overflow and invalid arguments in every `fix` method: these
  are programmer-controlled invariants (AGENTS.MD). Release builds wrap, identically on every peer.
  The native `+` and `-` operators cannot be checked.
- **Conversion boundaries.** Data authored in decimal is parsed and converted to fixed point at load;
  parsing and conversion are deterministic. The view converts fixed to `float32` once per visible
  entity per frame. Nothing else crosses.
- **The world is right-handed with Z up.** A sim `fix.Vec2` is the world's (X, Y) ground position
  and height is Z, so a 2D sim moves units on the ground plane without remapping axes. The view
  builds `ms3.Vec{X, Y, Z}` from them; geometry's 3D types need no convention of their own.
- **Float math outside the sim is geometry's**: `ms3` (vectors, `Mat4`, quaternions, boxes, planes)
  for camera, transforms, culling and the software backend's vertex stage, `ms2` and `ms1` for 2D and
  scalars. The engine writes no float vector or matrix types of its own; what it lacks is added to
  geometry, with tests, when engine code first needs it, as projection, look-at and frustum tests
  were. Sim packages never import `ms*` or `md*`: `math32` has
  per-architecture assembly, so their results may differ between peers. geometry's `i2` and `i3`
  use `int`, 32 bits on microcontrollers and 64 on desktops, so they hold view-side indices only.

Why fixed point rather than deterministic floats:

- Go avoids the two main reasons streflop exists in C++ (x87 and fast-math flags), but FMA fusion,
  per-architecture `math` assembly, a second compiler (TinyGo) and soft-float MCUs remain. Each one
  silently desyncs a lockstep game.
- Integer arithmetic is defined identically by the Go spec on every target, including wrap-around.
- Integer math is deterministic on the GPU as well; float math is not, across vendors. Fixed point
  keeps the door open to sim work in compute shaders.
- On a microcontroller without an FPU, fixed point is 10 to 50 times faster than soft-float. On a
  64-bit host, add, subtract and multiply cost the same as float; division and trigonometry cost
  more and are kept out of hot loops (compare squared distances, use binary angles).

What it costs: every quantity needs a range and precision decision (squared distances need `Wide`);
multiplication and division are method calls; we write our own sqrt, trig and physics instead of
using float libraries.

**No float/fixed abstraction.** A generic number interface (`Engine[F Float]` over a method set such
as `Add`, `FMA`) was considered and rejected. Go calls methods on type parameters through dictionaries
and generally does not inline them, so every arithmetic operation in the hottest loops becomes an
indirect call. Every sim type would become generic. And the float and fixed instantiations would
still round differently: two games, a doubled test matrix. A build-tag type switch is free at run
time but has the same two-games problem.

## 8. Memory

AGENTS.MD already requires static, known allocations made up front, `Configure`/`Reset` that reuse
memory, and `[]byte` over `string`. This section adds what an engine needs on top.

**Rule: zero allocations per tick and per frame in steady state.** Allocation happens at startup,
in `Configure`, between matches (`Reset`), and in tools. CI enforces it: `testing.AllocsPerRun` over
`Step` after warm-up, and a headless replay benchmark that checks `runtime.MemStats.Mallocs` does not
move. With no steady-state allocation the garbage collector has nothing to do.

This is stricter than Recoil. Recoil pools its churniest objects (units, features, projectiles,
weapons) in static arrays on 64-bit builds, but uses standard containers and a replaced general
allocator (mimalloc) everywhere else (`Recoil: rts/System/MemPoolTypes.h`,
`rts/System/MemoryOverride.cpp`). We do not have a fast general allocator to lean on, and we run on
microcontrollers.

Lifetimes. Every buffer belongs to exactly one:

| Lifetime | Reset when | Examples |
|---|---|---|
| Engine | Process exit | GPU device, pipelines, worker pool, def tables of a loaded content set |
| Match | `Reset` between matches | Entity arenas, grids, path caches, script state arena |
| Tick scratch | Start of each tick | Commands for the tick, events (beside the sim state, 13.1), query results, gather outputs |
| Frame scratch | Start of each frame | Draw list, upload staging, debug geometry, UI draw list |
| Worker scratch | Owned by one worker index | Per-worker query vectors, per-worker search state |

Rules:

- **Sim state is plain.** It holds only integers of 8, 16 and 32 bits, in arrays and structs, with
  no padding anywhere, a size that is a multiple of 4 and an alignment of at least 4. Each banned
  kind has a reason:
  - pointers, strings, slices, maps, interfaces and funcs are not values a byte copy carries;
  - a bool holding a byte other than 0 or 1 is undefined behaviour;
  - floats break determinism (section 6);
  - `int`, `uint` and `uintptr` change size with the target;
  - 64-bit integers align to 8 on 64-bit targets and to 4 on 32-bit ones, so the same struct
    would lay out differently;
  - padding bytes are undefined, so two peers would sum them differently.

  `audit.Plain` checks these rules, and each game's tests run it on the state type
  (`locksteptest.Twin` runs it first). Plain state pays three ways: the GC never scans it
  (intrusive measured a 200k-node arena marking in 86 µs against 10 ms for the pointer tree); a
  snapshot is a byte copy; and `lockstep.Words` views it as the words the checksum reads. Targets
  are little-endian; the `lockstep` package refuses to build on a big-endian one.
- **Overflow is reported, not grown.** A full buffer makes the operation return false or a sentinel
  and increments a counter the profiler shows (kui's `Scene.Errors`, `DrawList.Need` and sticky `Err`
  are the model). Each such counter has a documented consequence: dropped particle, delayed path,
  rejected command.
- **Scratch is borrowed by index, never by pointer kept across calls.** Recoil hands out query
  vectors from a fixed per-thread cache of three and takes them back when the query object goes out
  of scope (`Recoil: rts/Sim/Misc/QuadField.h`, `QueryVectorCache`).
- **The microcontroller build is the same code with smaller `Configure` numbers.** Recoil does the
  same at a smaller scale: on 32-bit builds its pools switch from fully static arrays to fixed-size
  chunks allocated on first use (`Recoil: rts/Sim/Units/UnitMemPool.h`).

## 9. Entities, handles and data

**Rule: entities are slots in pointer-free arenas, named by generational handles.**

- **Handles, not pointers.** A handle is a slot index plus a generation; a stale handle resolves to
  the null sink and reads as empty (intrusive's contract). kui's `Handle` (24-bit index, 8-bit
  generation) follows the same idea. Ours is `intrusive.Ref`: two `uint32`s, plain, so it is
  stored in state, sent in commands and saved, and it names the same thing in every byte copy of
  the arena.
- **Store handles in data; resolve them to refs when walking.** Never store an `LAOTRef` or any
  pointer in an arena element (intrusive's rule). Never store a bare index either: after a delete
  it names whatever lands in the slot next.
- **The arena is in the state.** A LAOT's whole state is an `intrusive.Header` and an array of
  `intrusive.Thing`, declared inside the sim's state. The LAOT is a view of them (`Attach`), kept
  outside the state and attached again at the start of every tick, which is O(1), so a loaded or
  copied state needs nothing more. Each loop over its links stops after as many steps as it has
  slots, and a link past the end resolves to the null sink, so bytes that a bad load corrupted make
  operations refuse rather than hang or panic; `Check` reports them.
- **Views live long.** Keep a view where it lasts, in the sim or in a check's closure, made once,
  and attach it again to each state it reads. A ref points back at its view. gc sees that a ref
  from a view in a local never outlives the call, but TinyGo moves such a view to the heap: the toy
  allocated 14 times a tick on TinyGo until its checks kept their views.
- **No death-dependence graphs.** Recoil objects register "death dependences" on each other (around
  thirty dependence types) so that a dying object can null out every raw pointer to it, and the
  dependency callbacks can recursively create new objects during destruction
  (`Recoil: rts/System/Object.h`, `rts/System/MemPoolTypes.h`). Generational handles remove the whole
  mechanism: whoever holds a handle checks it when using it.
- **Deferred deletion.** Killing an entity marks it dying; it is freed at the start of the next tick.
  All handles stay readable for the rest of the tick in which it died (`Recoil:
  rts/Sim/Units/UnitHandler.cpp`, `unitsToBeRemoved`). `arena.Graveyard` does it: a list of handles
  in the state. `Kill` adds a thing unless it or an ancestor is already dying, `Dying` answers for
  its subtree too, and `Flush` frees them all, with their subtrees, at the start of the tick.
- **Delayed slot reuse where generations are narrow.** Recoil returns freed unit IDs to a holding list
  that is only recycled when fresh IDs run out (`Recoil: rts/Sim/Misc/SimObjectIDPool.cpp`). With an
  8-bit generation, reuse a slot as late as possible (FIFO), so a generation does not wrap while
  stale handles are still around. A 32-bit generation can use a LIFO freelist.
- **Hierarchy goes in a LAOT.** Transports and cargo, containers, attachments and model piece trees
  are trees of things; the LAOT gives them constant-time moves and safe deletion of subtrees.
- **Fixed slots are enough while nothing holds a reference.** An array of entities, with a state
  that marks a free slot and a generation per slot, is an arena too. It is enough while nothing in
  the state refers to an entity across ticks and nothing is a tree. The zombies game keeps its 48
  zombies this way: what to shoot or chase is found again every tick, and an event names a slot,
  which the view checks against the generation. A LAOT earns its 24 bytes per thing once a stored
  reference or a hierarchy appears, and from then on those references are handles.

**Defs, kinds and variety.**

- **Defs are immutable tables loaded at `Configure`.** An entity holds a small `DefID`. Fields that
  hot code reads every tick are copied into the entity or into a flat per-def table at load. BAR's
  guide says it outright: reading def tables is slow, so cache the fields you need when loading
  (`BAR: AGENTS.md`, `CONTRIBUTING.md`).
- **Variety comes from data first, kinds second, scripts third.** BAR has hundreds of unit types, yet
  Recoil has only three subclasses of its unit class (builder, factory, extractor building;
  `Recoil: rts/Sim/Units/UnitMemPool.h`). Almost all variety lives in def data.
- **Kinds are an enum and a `switch`, not a class hierarchy.** Recoil's hot loops call virtual
  methods per unit across a deep hierarchy (object, world object, solid object, unit, ...). We switch
  on a kind over arrays, which the compiler can inline and the branch predictor can learn.
- **Dense per-system lists for sweeps.** Each system iterates a packed list of the handles it cares
  about (moving units, animating pieces, live projectiles), removing with swap-remove. Recoil's
  `FreeListMapCompact` is a dense array plus a key-to-position map
  (`Recoil: rts/System/FreeListMap.h`). Keep a back-index in the entity when removal is frequent; a
  linear search is fine when it is rare (Recoil finds a dying unit in `activeUnits` with `std::find`).
  `arena.List` is the list, in the state: `Remove` returns the handle it moved, whose back-index
  the system fixes. A sweep removes the handles that no longer resolve as it meets them, so freeing
  a thing never has to find every list it is in.
- **No generic ECS library.** Recoil bolted EnTT onto a few hot systems late in its life (movement,
  economy, pathing). We start with plain arrays per system and get the same benefit without a
  framework.
- **Array of structs by default.** Split hot and cold fields, or go to struct of arrays, only for the
  one or two loops a profile names.

## 10. Scheduling and amortization

**Rule: an idle entity costs nothing per tick.** At Recoil scale about 60% of entities are buildings
that do almost nothing most ticks. Only entities in an active set (moving, animating, firing, with
pending events) are visited every tick.

- **Rate tiers.** Work runs every tick, every 3, every 15 or every 30 ticks, with offsets so heavy
  tiers do not land on the same tick. Recoil names these in one header with explicit tick offsets
  per system (`Recoil: rts/System/Ecs/SlowUpdate.h`).
- **Staggered slow updates.** Periodic per-entity work is spread across its period. Recoil updates
  `len(active)/15 + 1` units per tick from a moving cursor (`Recoil: rts/Sim/Units/UnitHandler.cpp`,
  `SlowUpdateUnits`), and elsewhere uses `(tick + id) % period == 0`. The cursor spreads load evenly
  even when IDs cluster; the modulo needs no state. BAR's game code staggers the same way.
- **Rate limits on expensive requests.** A unit may request a new path at most once every N ticks
  (BAR sets `pfRepathMaxRateInFrames = 150`).
- **Staleness is declared.** Every derived value states how stale it may be. Recoil recomputes model
  bounding volumes in slow updates because "they don't have much of an effect if updated late-ish".
- **New entities start next tick.** Things created during an update loop get their first update on
  the next tick, so loops never chase a growing list.
- **Fidelity knobs belong to the game.** The engine exposes resolutions and rates through `Configure`;
  the game picks its trade-off. Recoil exposes line-of-sight map resolution as a mip level; its
  default is 1 and BAR runs at 3, an eighth of the resolution in each axis, for speed
  (`BAR: gamedata/modrules.lua`).

## 11. Spatial structures

**Rule: uniform grids first.** A family of grids whose cell sizes are powers of two of one base
square, each subsystem picking its own resolution.

Recoil's family: an 8-unit heightmap square, a 16-unit build grid, 128-unit cells for proximity
queries (`QuadField`), line-of-sight and radar maps at configurable mip levels, and 16-square blocks
for pathfinding damage tracking (`Recoil: rts/Sim/Misc/GlobalConstants.h`, `QuadField.h`,
`rts/Sim/Path/QTPFS/PathManager.h`).

- **Incremental maintenance.** An entity moves between cells only when it crosses a boundary; grids
  are never rebuilt per tick.
- **Deduplicate with stamps, not sets.** A query bumps a counter and stamps each entity it visits;
  an entity whose stamp equals the counter was already visited. Recoil keeps one stamp per worker
  thread (`Recoil: rts/Sim/Misc/QuadField.cpp`, `mtTempNum`). No clearing, no hash set.
- **Coarse counts for early rejection.** Recoil keeps per-team unit counts on coarser cells so "are
  there enemies near here?" usually answers without touching a unit (`MayHaveEnemyUnits`).
- **Share and memoize expensive results.** Line of sight is a reference-counted grid. A sight
  footprint is computed by ray casting once and shared by every unit with the same cell, radius,
  team and height. Footprints are stored run-length encoded, kept in a cache after release, and
  removed with a delay after death (`Recoil: rts/Sim/Misc/LosHandler.h`). Path requests with the same
  endpoints and movement class share one search (`QTPFS` shared paths).
- **Trees only for sparse hierarchical data.** Recoil's quadtree pathfinder uses a tree because
  regions of equal cost are large and few. Containment and attachment use the LAOT.
- **Grid queries read data, not callbacks.** What blocks whom is a table: a height per kind of
  cell for each class of query, and gates that read bytes of the sim state in place. A query
  visits a cell in a few nanoseconds. The compiler does not inline a generic or interface call
  inside a loop that is not itself inlined. Go's calling convention also leaves every register to
  the caller, so a call per cell saves and restores the loop's whole state. The hot loop therefore
  reads the cell bytes itself.
- **One rectangle is the unit; worlds compose it.** The loops over cells work on one rectangle and
  treat what lies outside it as someone else's. A fixed map is one rectangle whose edge is a wall. A
  streamed world is many: a query runs the same loop in one chunk, crosses into the next, and goes
  on, paying a lookup per chunk crossed, never per cell. A position in a streamed world is a chunk
  plus a point inside it, because one fixed-point number spans too little.
- **Bodies are open, cells half open.** A body's side that lies on a cell boundary does not reach
  into the cell beyond it. A body may then stand flush with a wall, and one cell wide fits a
  corridor one cell wide. A mirrored map also gives mirrored answers, the grid's share of section
  7's mirror symmetry. A body of no width has the cell of its point.
- **A field read across ticks is state, and what reads it reads only that state.** A flow field
  refreshed every few ticks and read in between is sim state, like any value agents act on. What
  reads it, such as the next cell downhill, reads the distances alone and never the grid they were
  searched over, so a state loaded between refreshes walks exactly as it did. The search and the
  plane it runs on are scratch (section 8). Recoil leaves its paths out of saves and checksums
  because a loaded game there need not continue identically (`Recoil:
  rts/Sim/MoveTypes/GroundMoveType.cpp`, `PostLoad`); a lockstep game must.

## 12. Parallelism

AGENTS.MD makes the lowest tiers single-threaded. The engine stays that way except where a profile
demands otherwise.

**Rule: parallelize only homogeneous hot loops, as gather/apply.** In the whole of Recoil there are
about fifty parallel-for sites; everything else is single-threaded.

- **Gather/apply.** A parallel phase only reads shared state and writes per-entity or per-worker
  outputs. A single-threaded phase then applies those outputs in canonical order. Recoil's ground
  movement is the reference: parallel path-plan and position phases, parallel collision detection that
  records collision events per unit, then a single-threaded pass that applies the events in order,
  because they change synced state (`Recoil: rts/Sim/MoveTypes/Systems/GroundMoveSystem.cpp`).
- **Results do not depend on worker count.** Each item writes only its own slot; reductions run in a
  fixed order. `par.Pool` (from pute) gives bit-identical results for any number of workers; the
  engine holds the same bar.
- **One fixed pool, from `Configure`.** Workers are spawned once and stopped at shutdown; running a
  loop on them spawns and allocates nothing (`par.Pool`). A pool of one worker, the caller, is a
  valid configuration and runs the same code serially: that is the web and MCU path. Recoil's
  thread pool compiles to single-threaded stubs when threading is disabled
  (`Recoil: rts/System/Threading/ThreadPool.h`).
- **Background jobs own their state.** Recoil's pathfinder searches on idle workers in the
  background because each worker has its own search state, independent of sim state.
- **View work may run freely in parallel** (culling, interpolation, effects) as long as there are no
  data races; it does not need to be deterministic.
- **Order that scripts can observe is part of the contract.** Recoil accepted parallel unit movement
  (a large win that no game could observe) and refuses to parallelize per-unit updates because games
  observe their order (`Recoil: coding-agents/BACKWARDS_COMPATIBILITY.md`). Decide early what order
  scripts see, then never parallelize across it.

## 13. Events, commands and scripts

### 13.1 Events

**Rule: events are how the sim tells the view and the tools what happened in a tick. They are kept
beside the state, never in it.**

- **Events replace the sim's calls into the view.** Recoil's sim plays sounds and starts effects
  itself: a weapon that fires plays its sound (`Recoil: rts/Sim/Weapons/Weapon.cpp`,
  `Channels::Battle->PlayRandomSample`), and a projectile starts its explosion
  (`rts/Sim/Projectiles/PieceProjectile.cpp`, `explGenHandler.GenExplosion`). Section 5 forbids
  that. Our sim appends an event; after the tick the view turns it into sounds (section 5.1) and
  particles, the server into log lines, and checks into evidence.
- **Event kinds are an enum** with `stringer` names. Payloads are fixed-size plain values, so events
  live in arrays. Recoil lists close to two hundred events in one X-macro file
  (`Recoil: rts/System/Events.def`). Until the engine emits events of its own, the type is the
  game's: zombies' is 12 bytes (a position, a kind and three bytes that name slots), 64 a tick.
  An engine event as first sketched here (kind, tick, subject handle, other handle, a few integer
  parameters) would be 32 bytes.
- **A tick's events are kept beside the state, never in it.** The game owns their buffer and gives
  it to its sim when it configures it. The sim clears it when a step begins and appends to it during
  the step. The slice the sim hands out aliases the buffer until the next step, as `Commands.All`
  does. Reasons:
  - The state is the sim's truth. Kept in it, events would ride into the checksum, snapshots, saves
    and every copy a peer keeps (an interpolating client's previous state, a `Watch`'s), and the
    sim would zero the whole array each tick only to keep the checksum equal. AGENTS.MD calls state
    that ties tiers together accidental complexity.
  - Each peer sizes its own buffer, as `Configure` sizes everything else: a server that runs checks
    keeps every event, and a microcontroller's view fewer. Kept in the state, the size would be
    part of the sync format, the same on every peer.
  - The sync format changes only when the truth does. In the state, an event added for a new sound
    would change the layout, the checksums and the snapshot version, and old replays would no
    longer verify.
  - Each tier is tested alone: a view test is given events, and a sim test reads its events without
    checksums.
  - Results stay with their producer and the consumer reads them, as lneto's `icmpv4.Client` keeps
    its echo results in their own lists, apart from its protocol state.
- **Checks and replays reach events from above.** A game's checks read its sim's events through the
  closures it builds them as, over the sim it hands to `Watch` and `audit.Replay`. `lockstep` knows
  nothing of events: `Check`, `Machine`, `Watch` and `Replay` stay as they are, and every tier
  depends only on those below it.
- **A full buffer drops and counts.** A peer's view misses an effect; the state misses nothing.
  Where every event matters, as on a server that checks, a check reports the count.
- **The view reads a tick's events right after that tick,** so a frame that runs several ticks sees
  them all. Ticks run late, to catch up, skip their effects (zombies' `Ticked(late)`).
- **Predicted effects play once.** A peer plays the effects of its own entity when it predicts
  them, and skips that entity's events when the confirmed tick reports them (zombies' `Acted`, and
  `mine` in its `Ticked`). Rollback would step ticks again and report their events again; the view
  would then have to tell them apart by tick, kind and subject (section 24).
- **Pay only for what is subscribed.** Each event kind has a subscriber list; nobody is called for an
  event they did not ask for (`Recoil: rts/System/EventHandler.h`). This is for scripts (section
  13.3) and engine systems. A view written in Go subscribes by its `switch` over the array.
- **Per-def watch masks** gate expensive per-entity events. In Recoil a game must opt in per unit
  type before collision and similar callbacks fire (`SetWatchUnit`, `SetWatchWeapon`).
- **Events produced in parallel phases are deferred** to per-entity or per-worker buffers and
  dispatched in a single-threaded phase in canonical order (Recoil's movement `issue_events` and its
  deferred script callins).
- **Veto hooks** (synchronous "may this happen?" calls into scripts) are rare and expensive. Prefer a
  command that the engine validates.

### 13.2 Commands

A tick's input (section 5) is a `lockstep.Input` of two parts. It is the unit of replay and of
network traffic.

- **Controls**, one per seat: the game's own plain struct of action bits and aim, such as 8 bytes
  of buttons, yaw and pitch. A control is held: it stays as it was until its seat changes it. A
  shooter changes it most ticks, so it travels as itself, not as a command per change. An RTS has
  none and uses `struct{}`. Engines in the Quake line split input the same way: a user command per
  tick, beside rarer string commands.
- **Commands**: discrete acts, such as an order, a purchase, a console edit or a join.
  `inductance.Command` is 16 bytes: a 16-bit kind, the sender's seat, an options byte and three
  `int32` arguments (fixed-point coordinates, a handle's index and generation, values). Recoil's is
  an id, an options byte and up to 8 inline parameters (`Recoil:
  rts/Sim/Units/CommandAI/Command.h`).

Rules:

- **Kinds below `CommandGame` are the engine's**: none, join, leave and back. A game numbers its
  own from `CommandGame`. A kind the sim does not know does nothing.
- **The sender is the host's word.** `Commands.Push` writes `From` itself, refuses the engine's
  kinds from any seat but `Host`, and counts what it refuses. Recoil's server likewise checks only
  that a message's player is its connection's, then broadcasts it (`Recoil:
  rts/Net/GameServer.cpp`, `WrongPlayer`).
- **Each kind is validated where it is applied.** That covers its sender's right (ownership, or a
  set of admins kept in state), its ranges, and its handles, which resolve to the null sink when
  stale. Engine kinds too: the sim checks that they come from `Host`, as a log it replays does not
  pass through `Push`. Any command is valid input: one that makes no sense does nothing, and the
  sim may count it in its state. Recoil's peers check ownership as they apply a command (`Recoil:
  rts/Net/NetCommands.cpp`, `CanControlTeam`).
- **Privileged commands are game kinds** whose application checks a set kept in the state: debug
  and console edits, as zombies' operations are. There is no second channel.
- **A command carries no tick.** It applies at the tick of the input it travels in, as a Recoil
  command applies at its place between two `NEWFRAME` messages.
- **Bytes carry only what changed.** `lockstep.Encoder` writes the controls that changed, and the
  commands; a tick with neither writes nothing. Controls are held outside the state, so the first
  input a reader sees must hold them all. The encoder is told (`Full`) after a keyframe, after a
  record the log refused, and when a peer joins, and a `lockstep.Decoder` refuses anything else as
  a first input. `Encode(dst, in)` writes into the caller's memory and never allocates: a `dst` too
  short gives `ErrCapacity` and leaves the encoder as it was, and `lockstep.InputSize` says how many
  bytes are always enough (8 seats of 8-byte controls and 4 commands: 130).
- **One input, one payload.** The decoder accepts only what the encoder writes, so every payload it
  accepts encodes back to itself. The fuzzer checks this. Malformed bytes give `ErrFormat` and
  leave the decoder as it was.
- **Rebinding keys stays in the view.** Controls carry actions; the client maps keys to them and
  computes them from the keys held each frame. A log whose bits mean something else is of another
  `Header.Game`, which a replay refuses.

### 13.3 Scripts: the engine/game seam

The engine provides mechanism; the game provides policy. In BAR, policy is over three hundred Lua
widgets (UI, view) and over three hundred Lua gadgets (game rules, sim) on top of Recoil. Our seam is
an interface that compiled Go, a bytecode VM or WASM can implement, with hot reload, sandboxing and
coroutines as capabilities whose cost the game developer configures.

```go
package script

// ID names a script. 0 is the null script: it runs nothing and never fails.
type ID uint16

// Script is one program over the game's context C: whatever the game hands its scripts to read
// the world and push commands. The engine has no world type and no event type (both are the
// game's, section 24), so the seam is generic over C. Every method but Run runs at load only.
type Script[C any] interface {
	// Info returns what the runner needs to schedule the script. A value: no ownership.
	Info() Info
	// AppendName appends the script's name to dst and returns it. The caller owns dst.
	AppendName(dst []byte) []byte
	// Sum returns what defines its behaviour: a hash of its bytecode or WASM module, or a
	// version that compiled Go raises when it changes.
	Sum() uint32
	// Run runs the instances in batch, which are due this tick. batch and words are the runner's
	// and valid only during the call. It reads the world through c, writes only its instances'
	// words and their Wake, and pushes commands through c, which the sim applies after the
	// script phase.
	Run(c C, batch []Instance, words []uint32)
}

// Runtime hosts scripts, sandboxes them and swaps their code. It owns all script code, names and
// coroutine stacks, reserved by its concrete Configure. Nothing here allocates.
type Runtime[C any] interface {
	// NumScripts returns one past the highest valid ID.
	NumScripts() int
	// Script returns the script for id. IDs are stable per name across Reload; the ID of a
	// removed script resolves to the null script.
	Script(id ID) Script[C]
	// Reload re-reads the source given to Configure, between ticks only. All or nothing: on error
	// the old scripts keep running. Reuses Configure's memory.
	Reload() error
	// Caps reports what this runtime supports.
	Caps() Caps
	// Sum combines every script's Sum: it goes into lockstep.Header.Content.
	Sum() uint32
}

// Info is what the runner needs to schedule a script.
type Info struct {
	Events uint64 // Event kinds of the game's that wake it, bit k for kind k: Recoil's watch masks.
	Period uint16 // Ticks between slow updates, staggered across instances; 0 for none.
	Words  uint16 // State words per instance.
}

// Instance is one entity running one script: 20 bytes, plain. It lives in the sim state, in an
// array the game declares at its own capacity, so it is summed, saved and replayed, and it
// survives a reload.
type Instance struct {
	Self   intrusive.Ref // The entity: a handle, never a pointer or a func value.
	Script ID
	Flags  uint16 // Bit 0: an event is pending this tick.
	State  uint32 // First of its Info.Words words in the state's word array.
	Wake   uint32 // Tick at which a sleeper resumes; 0 if not sleeping.
}

// Runner runs a tick's scripts. It is outside the state and attaches to the state's arrays at the
// start of every tick, in O(1), as a LAOT view does. Configure makes its batch scratch.
type Runner[C any] struct{ /* runtime, attached arrays, batch scratch, fault count */ }

func (r *Runner[C]) Configure(rt Runtime[C], cfg RunnerConfig) error
func (r *Runner[C]) Attach(inst []Instance, words []uint32)        // The state's arrays, each tick.
func (r *Runner[C]) Spawn(self intrusive.Ref, id ID) (int, error)   // ErrCapacity when full.
func (r *Runner[C]) Kill(i int)                                     // Freed at the end of the tick.
func (r *Runner[C]) Wants(i int, kind uint8) bool                   // Subscribed to the event kind.
func (r *Runner[C]) Mark(i int)                                     // Due this tick: it has an event.
func (r *Runner[C]) Step(tick uint32, c C)                          // Each script once, in ID order.
func (r *Runner[C]) Time(clock func() int64, cost []uint32)         // Optional: clock units per script's Run.
func (r *Runner[C]) Faults() int

type Caps uint8

const (
	CapHotReload  Caps = 1 << iota // Reload can change code.
	CapCoroutines                  // Scripts may sleep and wait inside Run.
	CapSnapshot                    // Coroutine state can be saved and restored as data.
)
```

`script/scriptgo` is the compiled-Go runtime: `Funcs[C]` configured with a slice of
`Entry[C]{Name, Version, Info, Run}` that the game owns, one per ID, entry 0 the null script. A
game rule in BAR's style, one system over every unit, is a script with a single instance.

Rules and reasons:

- **Entities store a script `ID`, never a func value.** A func value is a pointer: it would make the
  arena visible to the GC, and it cannot be saved, replayed or sent to a peer.
- **Scripts do not write the world.** They read through the game's context, write their own words, and append
  commands the engine applies after the script phase in canonical order (gather/apply). The order
  scripts run in within a tick cannot change results, scripts can later run in parallel, and the
  sandbox has a small surface.
- **One call per script per tick, with a batch.** The engine keeps a dense instance list per script
  (as Recoil keeps units per team and def) and puts only instances that have events, reached their
  `Wake` tick or hit their staggered period into the batch. This matters little for compiled Go and
  a lot for VM and WASM entry costs; BAR's guide warns that every engine call from Lua has overhead.
- **Hot math stays in the engine.** Scripts run at event and slow-update granularity. Per-tick,
  per-entity math belongs to engine systems that switch on kind over arrays.
- **Ownership.** The runtime owns code, names and coroutine stacks. The sim state owns instances
  and their words. The runner owns its batch scratch. The game owns its context, events and the
  command buffer scripts push into (tick scratch, fixed capacity: a full buffer makes `Push` return
  false and is counted).
- **Hashes are sync data.** The combined script hash goes into the game-start handshake, replay
  headers and desync reports. Per-script hashes tell a reload which scripts changed.
- **Several runtimes compose** through a `script.Mux` that implements `Runtime`, in the style of
  lneto's `udp.Mux`; the high bits of an `ID` pick the runtime.
- **Budgets are deterministic** (instructions), never time. A compiled-Go script that panics is
  recovered per `Run`; that script's instances fall back to the null script and `Faults` counts
  it, as BAR's `GameFrame` goes on past a failing gadget.

**Coroutines and state machines.** The compiled-Go runtime offers two ways to write a script:

- *Batch / state machine*: `func(c C, batch []Instance, words []uint32)`. Fastest, fully
  serializable, can run in parallel.
- *Coroutine*: `func(co *Co[C], self Instance)` with `co.Sleep(ticks) bool` and
  `co.Wait(kinds uint64) (kind uint8, ok bool)`; false means the coroutine was cancelled and must return now.
  Coroutines are a fixed pool of `MaxCoroutines` goroutine-backed workers created at `Configure` with
  `iter.Pull`, which hands control over directly without the scheduler, much more cheaply than
  channels, with exactly one side running at a time, so it stays deterministic. Workers are reused;
  cancellation is a flag that `Sleep` reads. Memory is `MaxCoroutines` goroutine stacks (TinyGo:
  `-stack-size`). With `MaxCoroutines = 0`, coroutine scripts fail at load.

What goroutine coroutines cost: two switches per resume (only for instances due this tick); stack
growth may allocate; and their local variables are invisible to snapshots, checksums and reloads.
Hence: **state that must survive lives in `Instance.State`; locals are scratch.** On reload, scripts
whose hash changed have their coroutines cancelled and restarted from the top with `State` intact.
Saving while compiled-Go coroutines are live falls back to replay fast-forward (section 17), the way
Recoil rejoins a running game. A VM can keep coroutine stacks as data, as Recoil's animation scripts
(COB) do with sleeping threads kept in a queue and validated on wake (`Recoil:
rts/Sim/Units/Scripts/CobEngine.h`); such a runtime reports `CapSnapshot`. A VM may also refuse
coroutine code when the game wants state machines only.

**Hot reload.** Compiled Go cannot swap its own code: the `plugin` package works on few platforms,
cannot unload, and does not exist under TinyGo or wasm. The compiled-Go runtime therefore reports no
`CapHotReload`. Hot reload comes from runtimes that interpret code: an interpreted-Go runtime for
development (the same source compiled for release; fixed-point integer math makes both
bit-identical, which a replay checksum verifies), WASM through a pure-Go runtime with a sandbox, or a
small integer VM that also fits a microcontroller. This document commits to the interface, not to an
implementation. An interpreter runs roughly 10 to 50 times slower per operation than compiled Go,
which is one more reason hot math stays in the engine.

In multiplayer, a reload is a command carrying the new combined hash, applied by every peer at the
same tick; a mismatch is a desync.

## 14. Rendering

**Rule: rendering consumes the sim; it never feeds it.** The pipeline has three stages:

```
view update (per frame, may run in parallel)
  interpolate transforms, cull against every camera, choose LOD or icon
      ↓
draw list (per frame, flat, backend neutral)
  one item per visible instance: a sort key (pass, material, mesh) and a slot
      ↓
backend (WebGPU or software)
  executes the sorted list as instanced draws
```

**The draw list** (`render.DrawList`) is frame scratch owned by the caller: one integer item per
visible instance, never grown, overflow counted.

- **Item = key and slot.** The key orders draws by pass, then material (a pipeline with its
  bindings; IDs of one pipeline are contiguous), then mesh. The slot names the instance's pose and,
  on the GPU, its per-instance data (section 14.2). An item never copies a transform: the GPU
  already holds transforms, uploaded at sim rate. Field widths and limits: section 24.
- **Items sort as integers, by key and then slot**: deterministic, and pose tables are walked in
  order. A run of items sharing a key is one instanced draw; the WebGPU backend uploads the run's
  slots as the instance attribute, as BAR's shaders read `uni[instData.y]`.
- **Cost.** 8 B per visible instance (80 KB at 10k, 4 KB at 500) and one sort per frame. The sort
  algorithm and its measurements: section 24.
- **Poses are a pluggable seam.** CPU backends learn where an instance is through
  `render.Poses`: `Poses(dst, items)` sets the transform of each item. `render.PoseTable` holds every slot's transform at the last two ticks
  and interpolates by `alpha` exactly as the vertex shader does: linear position and scale, and a
  normalized linear interpolation of the rotation along the shorter arc.

  | Poses | Memory | Per drawn instance |
  |---|---|---|
  | `*render.PoseTable` | 64 B per slot: 160 KB for 2500 entities | An nlerp: one square root, about 20 flops |
  | Game-defined, such as reading the fixed-point sim directly | None; converts only visible instances (section 7) | What the game computes, plus an interface call for every 8 |

  Desktop games and the WebGPU backend use the table. A microcontroller game whose table would not
  fit uses its own `Poses`.

  It takes items by the batch so that a game can share work among them, or a backend have them written
  to its own memory, without a change of the interface. The software `Stage` asks for 8 at a time, in 256 B
  of its own. In cycles that saves little, and only where a `Culler` left in what is not seen (i5-12400F,
  wasm and native): 157 → 138 and 56 → 49 for an instance that `Stage` culls, 648 → 485 and 142 → 107 with a
  `PoseTable`, and nothing measurable of the 1400 to 3000 of one that is drawn. Batches of 16 and 32 are no faster.

### 14.1 Culling and LOD

- **Brute force over a flat array.** Recoil tests every unit's bounding sphere against every camera
  (player, shadow, reflection, refraction), in parallel chunks, and records the result as per-camera
  bits on the object (`Recoil: rts/Rendering/Units/UnitDrawerData.cpp`). Ten thousand sphere tests
  take microseconds; no bounding-volume hierarchy is needed at that scale.
- **The game culls; the engine runs culling in parallel.** `render.Builder` hands chunks of slots
  to the game's `render.Culler`, which adds what the cameras see. Each chunk writes its items into
  its own share of a scratch buffer, in proportion to its slots, and sorts them there. The sorted
  chunks then merge into the list in one pass, an equal part of the list per worker. A worker finds
  where its part begins and ends in every chunk by narrowing a window per chunk around the split,
  then merges those pieces through a heap. That is two fork-joins per build, however many chunks
  there are. Equal items are the same integer, so the list is the same for any number of workers.
  A list with room for k items per slot never drops anything from a `Culler` that adds at most k
  per slot. Cost: scratch as large as the list (8 B per item), 64 B per chunk, 120 B per worker,
  and 48 B per chunk and worker.
- **Distant entities become icons**, which is the single largest level-of-detail win for top-down
  games. Recoil deprecated mesh levels (`Recoil: rts/Rendering/Common/ModelDrawerData.cpp`) and kept
  icons: a type per def with an atlas rectangle, a size and a draw order, switched per unit per
  frame in parallel chunks, drawn after the world in team colour (`rts/Rendering/IconHandler.h`,
  `rts/Rendering/Units/UnitDrawer.cpp`).
- **Choosing a level is culling.** The `Culler` already picks each instance's key. A level of detail
  is another mesh in it; an icon is an item in an icon pass whose mesh field names the icon and
  whose material field names a palette entry, such as the team colour. No second list, no second
  cull. Icon passes order icons by tier, as Recoil's draw orders do (structures, ground, air).
- **Measured in pixels covered**, not distance: `Camera.Size(h).Pixels(radius, depth)`. At a lower
  resolution, far meshes and icons come sooner, where the software backend needs the saving.
  Recoil offers this as `UnitIconsAsUI`; its default is distance with a factor per icon.
- **A few mesh levels, a table per def**, read by every culling worker:

  ```go
  type Size struct{ k, near float32; persp bool } // render: per camera and frame, a value.
  func (c *Camera) Size(h int) Size                // h: the whole screen's height, not a band's.
  func (s Size) Pixels(r, d float32) float32       // Radius r at view depth d, in pixels.

  type LOD struct {                 // render: 20 bytes, plain, filled at load (section 9).
  	Mesh      [MaxLevels]MeshID   // Most detailed first; MaxLevels = 4.
  	MinPixels [MaxLevels]uint16   // Level i draws while the radius covers at least this many pixels.
  	Levels    uint8
  	HasIcon   uint8               // Below the last level: the icon, or nothing.
  	Icon      IconID              // The game's, as MeshIDs are.
  }
  func (l *LOD) Pick(px float32) int // A level below Levels, Levels for the icon, -1 for nothing.
  ```

  Depths below the camera's `Near` count as `Near`, so a sphere around the eye picks the most
  detailed level rather than vanishing. The distance to the eye may stand in for the depth: it is
  never less, and covers fewer pixels only towards the screen's edges. One level with `MinPixels`
  0 draws that mesh at every size: a def without levels. The zero `LOD` draws nothing; the zero
  `Size` covers no pixels.
- **Icons in software are fixed-size masks** painted after the world, without depth: a
  `rendersoft.Atlas` of 8-bit coverage masks (caller-owned, may be flash), and `rendersoft.Sprites`,
  a store-per-frame list of 8-byte sprites projected from the icon passes (`Project`) and painted
  per band (`Paint`) through `raster.Rasterizer.Mask`, a span per mask row. `rendersoft.Config`
  gains `Passes`, the passes a stage draws as meshes, zero for all. Recoil's default grows icons
  with the square root of distance; masks do not scale cheaply in software, and the WebGPU backend
  can do it with instanced quads from the same items.
- Visibility for the local player (line of sight) is part of culling: unseen entities are never
  drawn.

### 14.2 GPU-resident entity data

- **One storage buffer of transforms** for all model instances and pieces. A transform is a
  quaternion, a translation and a uniform scale: 32 bytes instead of a 64-byte matrix, and easy to
  interpolate. Each entity gets a range of it (`Recoil: rts/Rendering/Models/ModelsMemStorage.h`).
- **One storage buffer of fixed-size per-entity blocks** with engine fields (handle, team, health,
  draw flags) and a fixed number of game-defined slots. Recoil's block is 128 bytes with 16 floats
  for the game, checked at compile time (`Recoil: rts/Rendering/Models/ModelsMemStorageDefs.h`).
  Games write single slots on events (BAR's `gl.SetUnitBufferUniforms`), never whole blocks per frame.
- **Shaders fetch per-entity data by slot.** BAR's overlay shaders (health bars, range rings,
  highlights) read the engine's per-unit block through an instance attribute holding the slot, and
  reuse the engine's culling bits (`BAR: luaui/Shaders/*`, `uni[instData.y]`). Positions are never
  re-uploaded by the game.
- **Upload only what changed.** A CPU mirror of each buffer carries a dirty mark per element; uploads
  coalesce dirty runs into spans (`Recoil: rts/Rendering/Common/UpdateList.h`,
  `rts/Rendering/ModelsDataUploader.cpp`).
- **We differ: per-entity GPU data changes at sim rate, not frame rate.** Recoil computes interpolated
  draw positions on the CPU every frame. We upload previous and current transforms when a tick lands
  and interpolate in the vertex shader with one per-frame uniform (`alpha`). Culling uses the current
  position with a radius enlarged by the maximum motion per tick.
- **Layouts are written once, in Go.** Buffer element types are Go structs with size assertions;
  the WGSL declarations are generated from them with a domain code builder (pute's `gpu.codeBuilder`),
  as Recoil generates GLSL from its C++ structs.

### 14.3 Retained instance tables

Overlays and effects that track entities (selection rings, health bars, lights, decals) keep a dense
instance buffer each, updated on events: push on create, swap-remove on destroy, upload only the
changed element. This is BAR's `InstanceVBOTable` (`BAR: modules/graphics/instancevbotable.lua`),
the building block its GL4 widgets use instead of drawing each entity every frame.

### 14.4 Immediate-mode drawing

Debug geometry, gizmos and ad-hoc lines use an immediate-mode API that appends to per-frame buffers,
reset each frame, with fixed capacity (Recoil's `TypedRenderBuffer`,
`rts/Rendering/GL/RenderBuffers.h`). Immediate interface, retained implementation.

### 14.5 Plan, commit, run

- Every pipeline, bind group layout, buffer and bind group is created in `Configure`. A frame only
  writes buffers, encodes passes and submits. This is pute's GPU backend: a planning pass records
  every dispatch's operands and creates bind groups before anything runs; an unplanned operation is an
  error (`pute/gpu/gpu.go`).
- **Frames in flight.** Per-frame staging slices are indexed by frame modulo the number of frames in
  flight, and reused only after the GPU reports completion through `Poll`. Recoil does the same with
  N-buffered persistently mapped buffers and fences (`Recoil: rts/Rendering/GL/StreamBuffer.h`).

### 14.6 Backends and capabilities

- **WebGPU backend.** Desktop through wgpu-native (as pute does) and the browser's WebGPU from wasm.
- **Software backend.** Consumes the same draw list and writes a framebuffer: a microcontroller's
  display, or an RGBA image on desktop and web. Required features: opaque meshes with flat or
  vertex colour, sprites and icons, and kui draw lists (section 15). Shadows, post-processing and
  similar are optional and skipped. When RAM cannot hold a full framebuffer (320×240 at 16 bits is
  150 KiB), it renders in horizontal bands.
  World triangles go through `render/raster`: integer subpixel edge functions under the top-left
  fill rule, a caller-owned integer depth buffer per band, flat or vertex colour, no floats. Painting
  in bands or tiles gives the same pixels as painting at once. It writes through the same `Target`
  method set as kui's software painter, so world and UI share each band buffer. Where the band is 32-bit
  pixels in memory, as on desktop and web, `raster.Painter` paints the same pixels in 33 to 65% of the
  time (section 24). It is a sink as the rasterizer is, and `Rasterizer.Resume` goes on over what it painted.
- **Conventions, shared by both backends.** `render.Camera` and `render.Transform` are plain,
  backend-neutral data, so a game moves between backends unchanged.
  - World: right-handed, Z up (section 7). View space looks down −Z with +Y up the screen.
  - Clip space is WebGPU's: x and y in [−w, w], z in [0, w], y up. The framebuffer's y grows down.
  - Matrices multiply column vectors: `MVP = Projection × View × Model`. geometry's `Mat4` stores
    rows, so the WebGPU backend uploads `m.Transpose().Array()`.
  - Front faces are counterclockwise seen from outside, as in glTF.
- **The software vertex stage hands batches of triangles to a pluggable sink.** `rendersoft.Stage` culls each mesh
  by its bounding sphere against the frustum, transforms every vertex once, rejects triangles
  wholly outside one plane, clips the rest, projects them to integer subpixels, culls back faces
  and hands them to a `rendersoft.Sink`, `Config.Batch` at a time. The stage never knows its sink, as lneto's
  `tcp.Handler` never knows its `tcp.Policy`: where triangles are kept is a choice per game and
  per platform, made without touching the stage. Its scratch is sized per vertex of the largest
  mesh and per triangle of a batch, at `Configure`. A sink has all triangles when `Draw` or `Submit`
  returns. `Stage.Submit` consumes a frame's draw list: each item draws
  `meshes[key.Mesh()]` at `poses.Pose(slot)`.
- **On several workers, the vertex stage runs in lanes.** `rendersoft.Stages` gives each worker its own
  `Stage` and splits the draw list into lanes: runs of consecutive items of about equal work. Lane
  i hands its triangles to sink i, so painting the sinks in order paints the list in order, and the
  pixels never depend on the number of workers (section 12). A single-core program never links it.

  | Sink | Memory | Vertex work | For |
  |---|---|---|---|
  | `rendersoft.List`: store per frame | 56 B per triangle (1000 → 56 KiB) in a caller-owned buffer, which can be a static array; overflow is counted and dropped | Once per frame. Each band then rejects every stored triangle outside it by its bounding box, about 20 integer operations | Microcontrollers with RAM to spare: the default |
  | `*raster.Rasterizer`: replay | None per triangle | Repeated for every band: the game calls `Begin` and `Draw` again per band | RAM-starved microcontrollers with an FPU; on soft float the repeated vertex work dominates |
  | A `rendersoft.List` per lane, painted in tiles by `rendersoft.Bins` | A `rendersoft.List` per lane, plus 4 B per (triangle, tile) pair in a caller-owned buffer, 8 B per tile and lane, 4 B per tile, and a depth tile per worker (2 B per pixel). When the pairs do not fit, triangles are painted in order while they fit and the rest are dropped whole and counted | Once per frame, by `rendersoft.Stages` on every worker. Binning is a counting sort of the pairs, O(pairs), each lane on its own worker; then the tiles are painted on every worker. No locks: lanes and tiles are disjoint. Each tile draws lane 0's triangles, then lane 1's, so the pixels match one `rendersoft.List`'s | Desktop and web |
  | WebGPU backend | GPU buffers (section 14.2) | On the GPU | Desktop and web games |

- **Clipping keeps shared edges watertight.** Triangles are clipped in clip space (Sutherland–
  Hodgman) against the near and far planes and a guard band, never against the screen: the
  rasterizer already clips to its band per pixel. The guard band only keeps projected coordinates
  inside the rasterizer's coordinate range, and lies so far out (section 24) that almost no triangle
  needs it. Each crossing edge is cut from its
  inside vertex toward its outside one, so the two triangles sharing it compute bit-identical
  points: they walk it in opposite directions. Clipped triangles take their facing from the sign
  of det[x y w] in clip space, which stays valid when vertices lie behind the eye.
- **A software frame reaches a desktop or browser screen through `bindings`.** The backend paints an
  RGBA `raster.Image`; a binding shows it. The core never imports a window, GL, WebGPU or
  `syscall/js` (section 2), and the same image can be read back in tests.
- **Presenting is a backend step, set by `render.Compose`.** A frame is a world picture at the
  resolution the game can afford and an overlay at the screen's, for text and HUD. Presenting
  smooths the world's edges if `Compose.Antialias` asks, scales it to the screen once by
  `Compose.Filter` (linear, or nearest for a blocky look), takes as much of its colour away as
  `Compose.Grey` says, and lays the overlay over it, so text stays sharp and in colour whatever the
  world is. Each layer has its contract, as kui's do:

  | Layer | What it is | Memory |
  |---|---|---|
  | `render.Compose`: `Filter`, `Antialias`, `Grey` | Backend-neutral vocabulary; the WebGPU backend reads it too | A value |
  | `rendersoft.Screen` | The software backend's present contract: `Resize`, `Size`, `Overlay(img, y0, y1)`, `Present(world, c)`, as kui's `display.Screen`. The host owns the window or canvas and tells the screen its size | Images stay the caller's; a screen keeps copies on the GPU or in the page |
  | `rendersoft.Memory` | A `Screen` in memory: composes on the CPU in integers into an image the caller reads, for tests, screenshots and runs without a window. The reference the other screens are tested against | One buffer, the caller's or `Allocate`'s, sized up front by `rendersoft.MemorySize` for the largest screen and world |
  | `presentwgpu.Screen` | WebGPU on desktop (wgpu-native) and in the browser (`navigator.gpu`), one Go API and one WGSL source: an FXAA pass, then a compose pass | World, smoothed and overlay textures, made again only when a size changes |
  | `presentdom.Screen` | The fallback where the browser has no WebGPU: a 2D canvas, `drawImage` scaling, `raster.Antialias` on the CPU | Two offscreen canvases; the smoothed world and its luma, one allocation |
  | `raster.Antialias` | The reference: FXAA in integers, a leaf. The WGSL pass mirrors it step for step and tests hold both to the same pixels | 1 B per pixel, the caller's or `Allocate`'s |

  A game picks `presentwgpu` when an adapter is found and `presentdom` otherwise: the capability
  and fallback the next bullet asks for. A GPU renderer, later, draws the world straight into
  `presentwgpu`'s world texture on the same device.
- **Every optional feature has a capability flag and a documented fallback.** BAR ships a
  no-geometry-shader version of each shader that uses one (`BAR: AGENTS.md`, `*_nogs` shaders).

## 15. UI: kui

kui (`github.com/soypat/kui`) is the UI library: menus, HUD, buttons, dropdowns, text inputs, file
browsers. It already runs on WebGPU (`kuiwgpu`), OpenGL (`kuigl`), the web (`kuidom`) and any host
loop, a microcontroller's included.

Its structure is the template for the engine's package tiers (section 2):

- `kui`: vocabulary and interfaces. Geometry, `Handle`, `Event` with `EventReader`/`EventWriter` and
  an `EventBuilder` for device drivers, the backend-neutral `DrawList`, `LayoutEngine`, font
  interfaces, `DirLister`, host `Request`s, a non-allocating error enum.
- `kui2go`: heapless implementations. `EventSPSC` queue, `LayoutBasic`, `EditLog`, text documents,
  `AsyncLister`.
- `kuiscene`: the full UI engine. A retained node tree with layout, hit testing, gesture routing,
  focus, text editing and painting, driven by `Configure`, `Step(now, events)`, `Events()`,
  `Paint(drawList)` and `Errors()`.
- `kuibatch`: turns a `DrawList` into instanced quads and a glyph atlas, in chunks handed to a `Sink`.
- `kuisoft`: paints a `DrawList` on the CPU, any region at a time, into a `kui.TargetCPU`.
- `bindings`: adapters to GLFW, wgpu, GL, the DOM, fonts and layout engines, in their own module.

**The core imports only kui's root package**, the UI's vocabulary as `render.DrawList` is the
world's: `Event`, `DrawList`, `Rect`, `Handle`, `FontFace`, `LayoutEngine`, `Tree`, `Request`, and
the painting interfaces `Painter`, `PainterCPU` and `TargetCPU` with `Diff`. The event queue, the
scene and its widgets and the painters (`kui2go`, `kuiscene`, `gesture`, `kuisoft`, `kuibatch`)
are the game's choice, handed in through those interfaces. A game may also write a `DrawList`
itself, with no scene at all. What the core misses in kui's root is added there first.

```
 platform input ──EventBuilder──► kui2go.EventSPSC (the game's)
                                       │ DrainEvents(evs)
                          ui.Router.Split(uiEvs, worldEvs, evs, taker)
                        ┌──────────────┴───────────────┐
              kuiscene.Step, or the game's code    controls → commands → sim
                        │ Paint(&list)
                  kui.DrawList ──► kui.Painter.Paint: ui/uisoft.Overlay on the CPU, or a GPU painter
```

- **Routing, `ui.Router`.** The UI sees input first and the world gets what the UI does not take,
  as in Recoil, where RmlUi and the Lua widgets see a press before camera and selection do, and
  the receiver that takes it keeps the pointer until release (`rts/Game/UI/MouseHandler.cpp`).
  `Split` asks the game's UI through `ui.Taker` (`TakesPointer`, `TakesKeys`; a kuiscene answers
  with `HitTest` and `Focus`) and writes each event to the caller's UI or world slice, or both
  for window events. A press is held per pointer source until released, so a thumb on an
  on-screen stick and a finger aiming at the world are routed apart; `Grab` (a modal menu) and
  `Locked` (a locked pointer) are the game's policy. 4 bytes, no allocation. UI events become
  commands; the UI never writes the sim.
- **Painting.** `kui.Painter` (`Paint(l) error`) is where every painter agrees: what differs, the
  surface and its size, is set up on the concrete type, so a game holds one Painter and picks
  the CPU, the GPU or both where it sets up. `ui/uisoft.Overlay` is the CPU one for
  `rendersoft.Screen`: it keeps a copy of the last list, finds with `kui.Diff` the regions where
  the new one paints differently, clears and repaints only those with a `kui.PainterCPU`
  (`kuisoft.Painter`) and sends only their rows with `Screen.Overlay`. On a microcontroller there
  is no overlay: the game calls `PaintAt` on each band after the world (section 14.6).

Lessons the engine copies wherever they apply:

| kui | Engine |
|---|---|
| Host owns the loop; time enters only as `Step(now, ...)` | Section 4 |
| Overflow is reported (`Scene.Errors`, `DrawList.Need`, sticky `Err`) | Section 8 |
| Caller-owned buffers via `Reset(buf...)` | All tick and frame buffers |
| Table-driven node kinds (`KindSpec`, at most 32, registered at `Configure`) | Kinds, script registry |
| One instance layout for one shader (`kuibatch.Instance`) | Section 14.2 |
| Chunk when full and hand to a `Sink`, never grow | Draw list submission |
| Non-blocking I/O returning `ErrWouldBlock`, polled by the host | Asset streaming |
| Side effects requested as data (`Request`: cursor, clipboard, text input) | Platform requests (audio, cursor, IME) |
| Seeded law tests and fuzzing against a reference (`TestWidgetLaws`, `LayoutBasic` against glay) | Section 18 |

## 16. Assets and data

- **Offline conversion.** Source assets (models, textures, maps, defs) are converted by tools into
  engine-native binary formats, as pute converts checkpoints once with `tools/convert.py`. The running
  engine never parses text formats in a hot path.
- **Formats are versioned** and carry a hash that goes into replay headers.
- **Names are fixed-size byte arrays** in arena elements (intrusive's `Name [16]byte`), resolved to
  IDs at load. Runtime lookups use IDs.
- **Precompute at load whatever hot code reads**, into flat per-def tables (section 9).
- **Streaming is non-blocking** and polled by the host loop, like kui's `AsyncLister`: the host
  decides whether I/O runs in goroutines, a thread or a DMA interrupt.
- **IDs are the game's.** `render.MeshID` and `audio.SoundID` index tables the game owns. The
  asset layer fills them; it keeps no registry and no ID type of its own. Recoil numbers defs by
  their place in a vector too (`Recoil: rts/Sim/Units/UnitDefHandler.h`).
- **One archive format, the pack**, where Recoil reads zip, 7z, directories and pools through a
  virtual file system for a lobby of maps and mods (`rts/System/FileSystem/VFSHandler.h`): a
  header, a directory of 32-byte entries sorted by name, and aligned data.
- **A view when the bytes are addressable, a copy otherwise**, as `audio.Source` does. A pack in
  memory (`go:embed`, flash, a whole fetched file) gives views; one in a file or behind HTTP is read
  with a `Loader` into memory the caller gives, in keyed loads started, peeked and popped as
  lneto's pings are.
- **Decoders live beside their types and validate** whatever a hot loop later indexes, such as
  vertex indices against the vertex count: bad bytes give `ErrFormat`, never a panic.
- **The content hash covers what the sim reads**: defs, maps and scripts, for
  `lockstep.Header.Content`. Recoil hashes every file of an archive and checks it at game start
  (`rts/System/FileSystem/ArchiveScanner.cpp`); a game that wants that strictness when a peer
  joins compares the sum over every kind.

```go
package asset

type Name [16]byte // Zero padded; NameOf(s string) (Name, bool) for the game's constant names.
type Kind uint8    // KindBlob, KindDefs, KindMap, KindScript (sim); KindMesh, KindPCM, KindMask, KindImage (view).
type Kinds uint32  // A set of kinds; SimKinds is defs, maps and scripts.

// Entry is one asset in a pack's directory: 32 bytes, plain.
type Entry struct {
	Name    Name
	Kind    Kind
	Version uint8  // Of the kind's format.
	Align   uint8  // log2 of the alignment its decoder needs.
	_       uint8
	Off     uint32 // From the start of the data.
	Size    uint32
	Sum     uint32 // Of the bytes; checked when a Loader reads them.
}

// Pack reads a pack held in memory, keeping b: views alias it, so it must not change.
type Pack struct{ /* directory and data, aliasing b */ }

func (p *Pack) Reset(b []byte) error            // Checks the directory; no copy.
func (p *Pack) Find(n Name) (i int, ok bool)    // Binary search.
func (p *Pack) Entry(i int) Entry
func (p *Pack) View(i int) []byte               // Aliases the pack.
func (p *Pack) Sum(kinds Kinds) uint32          // Sum(SimKinds) is lockstep.Header.Content.

// Loader reads a pack that is not in memory: reads run inside work given to run, as kui's
// AsyncLister's do. The directory goes into dir, the caller's.
type Loader struct{ /* run, src, dir, load slots */ }

func (l *Loader) Configure(run func(work func()), src io.ReaderAt, dir []Entry, cfg LoaderConfig) error
func (l *Loader) LoadStart(i int, dst []byte) (key uint32, err error) // dst is the caller's until LoadPop.
func (l *Loader) LoadPeek(key uint32) (done, ok bool)
func (l *Loader) LoadPop(key uint32) ([]byte, error)                  // ErrChecksum if the sum differs.

// Arena hands out aligned pieces of one buffer, freed all at once or back to a mark: a level's
// assets live until the next level.
type Arena struct{ /* buf, used */ }

func (a *Arena) Reset(buf []byte)
func (a *Arena) Take(n int, align uint8) ([]byte, bool)
func (a *Arena) Mark() int
func (a *Arena) Release(mark int)

// Records views b as defs of a plain type T, without copying.
func Records[T any](b []byte) ([]T, error)
```

Decoders: `rendersoft.DecodeMesh(b []byte, maxVertices int) (Mesh, error)` and
`audio.DecodeClip(b []byte) (Clip, error)`, both views of `b`. A tool, `asset/cmd/pack`, builds a
pack from a manifest of `name kind file` lines; it is written when a game has files to pack. A game
that makes its assets in code, as zombies does, uses none of this, and its content hash covers what
its sim reads.

## 17. Networking, replays and saves

- **Lockstep.** The host paces ticks and never waits for a peer: what reached it before a tick goes
  into that tick, and nothing is scheduled ahead. Recoil's server checks a command's sender and
  broadcasts it at once; its frame is its place among the `NEWFRAME`s of the ordered stream
  (`Recoil: rts/Net/GameServer.cpp`, `ProcessPacket`). A peer runs tick `t` once it holds `t`'s
  input. Only inputs travel, and a keyframe to a peer that joins (`Recoil:
  rts/Net/Protocol/NetMessageTypes.h`: `NETMSG_NEWFRAME`, `NETMSG_COMMAND`).
- **Held controls wait at the host, in an inbox per seat** (`lockstep.Inbox`). Each control carries
  the number its seat gave it, so a repeat, a late control and a lost one sort themselves out on any
  transport. A tick takes one control a seat, and tells each seat its ack: the number of the newest
  control taken, against which the client reconciles its prediction, and how many wait, by which it
  paces its sending. A flood pushes out the oldest, as Recoil drops a flooding player's oldest
  waiting packets past 512 (`ServerReadNet`). What to do with a backlog or a silence is the game's,
  a tier above.
- **The host writes each message once** (`lockstep.Stream`). The host's outbox is one ring of
  messages with a reader per peer, each at its own place. A message is for everyone or for one seat,
  so a joining peer's snapshot comes before the ticks after it, by construction. A peer keeps what
  it received in the same type, with one reader. When the ring is full the new message is refused,
  because a delta-coded stream with a hole in it is no use: the host drops or snapshots the slowest
  reader. Recoil's server instead copies every broadcast into each participant's queue
  (`Recoil: rts/Net/GameServer.cpp`, `Broadcast`).
- **Peers predict their own entity.** A peer keeps what it sent and the host has not taken in a
  `lockstep.Pending`, numbered as the host's `Inbox` numbers them. Each ack trims it, and the game
  replays what is left on the host's latest state for its own player alone. It paces its sending
  by how many of its controls wait at the host, and its playback by how many of the host's ticks
  wait with it, as Recoil's client consumes `30×speed + queued − 2×speed` frames a second to stay
  about two behind (`Recoil: rts/Net/NetCommands.cpp`). The rules are the game's, a tier above.
- **Checksums** are exchanged every few ticks (section 6).
- **Who waits for a slow peer is the game's.** Every peer runs the same ticks, so a peer whose sim
  cannot keep up is either waited for, by slowing everyone, or left to catch up alone.
  - An RTS waits. Peers report load and the host lowers the speed factor before anyone falls too
    far behind. Recoil's clients send the share of time their sim takes once a second
    (`Recoil: rts/Net/NetCommands.cpp`); its server looks every 2 s, aims at 60% load on the median
    peer or 75% on the slowest, smooths each change, and kicks nobody for lagging
    (`rts/Net/GameServer.cpp`, `LagProtection`).
  - A twitch shooter cannot. Slowing the world in wall time stretches every window to react in,
    while aiming stays real time. Its slow peer catches up alone, running late ticks without their
    effects, and is dropped when it cannot, as zombies does; its sim must fit its slowest device
    (section 3).
  - The engine gives both the mechanism: `Pacer.SetSpeed` on the host, and bursts, lag and `Start`
    on a peer. A load meter (the sim's share of wall time per window, the caller timing its own
    step) comes with the first game that waits (section 24). The policy, the report on the wire,
    and telling peers the speed so that their playback and `Pacer.Alpha` follow it are the game's.
- **Shots are judged by what the shooter saw** (lag compensation), in a twitch shooter that wants
  it. Not built; the pieces allow it, and they are the game's:
  - The control or command carries the tick its sender saw and the fraction between ticks
    (`Pacer.Alpha`, 8 bits are enough). The input log keeps them, so a replay judges alike.
  - The sim keeps a few ticks of hit-volume history in its state. Unlike events it changes
    outcomes, so every peer judges a shot alike and a snapshot carries the history to a peer that
    joins. That is the difference from a client-server shooter, where only the server judges and
    keeps about a second of player history (Valve's "Source Multiplayer Networking"; Bernier,
    "Latency Compensating Methods in Client/Server In-game Protocol Design and Optimization", 2001).
  - The sim caps how far back a shot may reach, as the claimed tick is untrusted input (section 5).
  - A shooter never slows everyone, so N ticks back is always the same wall time.
  - Estimated for zombies: 56 targets × about 12 B × 12 ticks (200 ms) ≈ 8 KB of state, about 18%
    of its world; and about 3 B more for each control sent while firing, or nearly none if the
    tick seen is coded against the control's number, which stays steady while sending and playing
    run at the same rate. Engine help, such as a plain ring indexed by tick, waits for a second
    game (section 20).
- **Widths match the wire.** Handles and IDs are identical on every peer, so commands carry them
  as-is; their widths are chosen with the wire in mind (section 3).
- **Transport is abstract**, in lneto's style: the engine does not assume UDP, TCP, WebRTC or a serial
  link.
- **One log serves replays, saves and late joins** (`lockstep.Log`). Recoil's demos are the
  recorded server message stream; ours is a stream of records:
  - a 28-byte header: magic, format, game version, content hash, seed and state size;
  - then records, each a kind byte, the tick delta and the length as uvarints, and a payload;
  - an *input* record holds the bytes of one tick's input, as `lockstep.Encoder` or the game wrote
    them. A tick without one is decoded from no bytes: for an encoder's payloads, the controls held
    and no commands. So a tick in which nothing changed costs nothing. A replay ends at the last
    record, so a host logs a sum of its last tick when it closes a log;
  - a *keyframe* holds a sum and the state's bytes;
  - a *sum* record holds a checksum to check a replay against;
  - a *finding* holds the evidence of a live check (below).

  The command log is the state log: replaying it re-simulates every transition exactly, at the
  cost of storing only the commands. `lockstep.Reader` never allocates, and returns `ErrFormat` on
  garbage rather than panicking; it is fuzzed.
- **Save = a log of one keyframe.** Because state is plain, a snapshot is a byte copy; there is no
  reflection serializer (Recoil needs its `creg` reflection system because its sim is full of
  pointers). A late join is a keyframe followed by the inputs since. When a runtime without
  `CapSnapshot` has live coroutines, saving and rejoining fall back to fast-forwarding a replay, as
  Recoil rejoins a running game.
- **Cheating is found in transitions.** In lockstep every peer computes the state from the commands,
  so a cheat that changes shared state desyncs, and the checksums catch it.

  What remains are cheats in the input:
  - aim that snaps onto a target;
  - reactions no human has;
  - aim that follows targets behind walls. Every peer holds the whole state, so lockstep cannot
    hide anything from a client, and a wallhack only has to draw it;
  - tampered commands.

  Checks over a transition, `lockstep.Check(prev, next, input)`, find them. The same function runs
  in two places:
  - *Live*, in a `lockstep.Watch` on the server or a peer, for cheap checks that are certain and
    act at once: flag or kick.
  - *Offline*, in `audit.Replay` over recorded logs, for statistical and expensive checks whose
    findings go to human review.

  So a check moves between the two without change; games usually run both. A finding is evidence
  for a person, not a verdict.

  A log is evidence only when the host that paces the ticks writes it. A client can forge its own
  log, sums included, by re-simulating it.

## 18. Profiling and testing

- **Timers are an enum, kept in a ring of frames.** Package `profile` (a leaf): a `Probe` is one
  number per frame, the time spent in a stage or a count; a `profile.Ring` keeps the last frames
  as rows of `uint32`, a cell per probe, in a buffer the caller gives (`Reset`) or `Allocate` makes
  once. No strings or allocation at run time. Recoil names every phase
  (`SCOPED_TIMER("Sim::Unit::MoveType")`), keeps 128 frames per timer and reports sim, update and
  draw as separate buckets (`Recoil: rts/System/TimeProfiler.h`); we keep the buckets as the
  engine's probes, below `ProbeGame`, and a game numbers its own from there.

  ```go
  prof.Allocate(nil, 128, int(ProbeLast)) // nil clock: nanoseconds. 128 × 24 × 4 B = 12 KiB.
  prof.Begin()                             // Ends the last frame, writing ProbeFrame.
  s := prof.Start(profile.ProbePaint)      // A Span is a value: no allocation, any nesting.
  paint()
  prof.Stop(s)
  prof.Add(ProbeTris, uint32(n))           // A count.
  paint := prof.Summarize(profile.ProbePaint, scratch[:60]) // Min, median, max, mean of 60 frames.
  line = paint.AppendText(line[:0], "paint", 1e6)            // "paint 9.4 12.0", milliseconds.
  ```

  The host times around the engine calls it makes, as it owns the loop (section 4); engine
  packages do not import `profile`. The clock is the host's: a fake one in tests, cycles from
  `internal/cycles` in a benchmark. A headless run that begins a row per tick has a ring of ticks:
  the median and worst tick of a replay benchmark, and later the load meter's input (section 24).
- **Counters** for every capacity overflow and every rate limit hit, shown in an in-game overlay
  drawn with kui.
- **Budget assertions** in benchmarks: a tick over budget at the design point fails CI.
- **Headless replay benchmarks**: recorded matches run without a display and report time per tick
  (median and worst) and the final checksum. A change that moves the checksum is a behaviour change
  and is reviewed as one.
- **Law and fuzz tests** for every data structure, against a simple reference implementation, in the
  style of intrusive's `Check()` after every mutation and kui's widget laws.
- **Allocation tests** (section 8).
- **Cycles, not wall time,** where the processor's clock changes speed, as a desktop's power
  setting makes it do up to 5 times. `perf_event_open` counts the user-space cycles and
  instructions of a process and its children without privileges (`perf_event_paranoid` 2), and
  `internal/cycles` wraps it. Benchmarks that call it report `cycles/` and `instr/` per op
  natively, as `render/raster`'s do; the program `internal/cmd/cycles` counts a whole run, such as
  node running a wasm benchmark, and two runs of different lengths give the cost of one op. On a
  quiet machine two builds compared by cycles agree within about 2%, where by wall time the same
  build swings 15% between runs. On a busy one, other programs sharing the core added up to 73% to
  the cycles of the same run; its instructions did not move by 0.1%, so they decide what cycles
  cannot.
  Wasm is profiled with `node --cpu-prof` on the test binary, which gives the time per Go
  function; `runtime/pprof` has no CPU profile in wasm.

## 19. Where we optimize and where we stay simple

This is the core trade-off of the engine, read off Recoil's code.

**Rule: complexity is spent in proportion to (calls per tick × entities touched) and to measured
share of frame time.** Per-tick, per-entity paths get the effort. Per-event and load-time paths stay
simple, even linear, until a profile says otherwise.

Where Recoil spends complexity, and why it pays:

| Area | What Recoil does | Why it pays |
|---|---|---|
| Movement and collision | Parallel gather phases, per-unit event buffers, ordered apply | Every mobile unit, every tick |
| Projectiles | Static pools, synced/unsynced split, parallel visual updates | Up to 128k, created and destroyed constantly |
| Line of sight | Reference-counted grids, shared footprints, run-length encoding, mip levels, delayed release | Ray casts are expensive and units move constantly |
| Proximity queries | Uniform grid, per-thread scratch, stamps, coarse team counts | Every weapon and unit asks every tick |
| Pathfinding | Background workers with private state, shared paths, damage tracked in blocks | The most expensive single algorithm |
| GPU upload | One transform buffer, dirty spans, persistent mapping with fences | Every visible model, every frame |
| Culling | Parallel, per-camera bits, icons | All units, every frame, several cameras |
| Script boundary | Subscriber lists, per-def watch masks | Per event, per unit |
| Object churn | Memory pools for units, features, projectiles, weapons | Allocation in the tick is the enemy |

Where Recoil stays simple, and why that is fine:

| Area | What Recoil does | Why it is fine |
|---|---|---|
| Threading model | Sim and draw serial on one main thread | No synchronization between them; parallelism only inside phases |
| Culling | Brute-force sphere tests, no hierarchy | 10k tests cost microseconds |
| Spatial structure | Uniform grids, not trees | Predictable, cache-friendly, trivial to update |
| Unit death | Linear `std::find` and erase in the active list | Rare compared to ticks |
| Unit types | A few classes with virtual methods | Variety lives in data |
| Cold data | Standard containers and a general allocator | Not in a hot path |
| Tiny caches | Linear search over three query vectors | n is three |
| Derived data | Bounding volumes refreshed late | Nobody can see it |
| Per-unit update | Single-threaded | Games observe the order; compatibility outweighs speed |

Where we deliberately differ from Recoil:

1. No allocation in steady state, instead of pools for hot objects plus a fast general allocator.
2. Generational handles and deferred deletion, instead of raw pointers and death-dependence graphs.
3. Pointer-free arenas: saves and snapshots are byte copies, with no reflection serializer.
4. Fixed-point sim math, instead of floats made deterministic by streflop.
5. Kind enums and data tables, instead of virtual class hierarchies.
6. Plain arrays per system, instead of a generic ECS library.
7. A script runtime interface with declared capabilities, instead of one embedded language.
8. Per-entity GPU data uploaded at sim rate and interpolated in shaders, instead of per-frame CPU
   interpolation.
9. One code base down to microcontrollers: same code, smaller `Configure`, a software backend.
10. A push-driven engine with a host-owned loop and no hidden goroutines beyond the configured pool.

## 20. Managing complexity

The working style follows Casey Muratori's.

- **Write the usage code first.** Design an API from the call site that needs it, then implement it.
- **Compress semantically, after repetition.** Extract a function or type when the second or third
  real instance appears, shaped by those instances, not before.
- **Non-pessimization before optimization.** Most performance comes from not doing needless work: no
  allocation in loops, no virtual call per element, no string formatting in hot paths, no per-frame
  re-upload of unchanged data. Optimize further only where a profile points.
- **Where there is one, there are many.** APIs take batches: `Run(c, batch)`, `DrainEvents(dst)`,
  instanced draws, gather outputs.
- **Switch on kind instead of polymorphism in hot loops** ("clean code, horrible performance").
- **Immediate-mode interfaces over retained implementations.** kui's scene, debug drawing and render
  submission are easy to call every frame and cheap underneath.
- **Know the numbers.** Every data structure states its bytes per element (as intrusive's README
  does); every hot loop knows its nanoseconds per element.
- **No frameworks.** The only plug-in points are the ones this document names: script runtimes,
  render backends, HAL adapters, layout engines and fonts through kui.
- **Every optimization states before and after**, in time and memory, in its change description.

## 21. Platform tiers

| | Desktop | Web | MCU |
|---|---|---|---|
| Compiler | gc | gc (wasm) | TinyGo |
| GPU | WebGPU through wgpu-native | Browser WebGPU | None: software backend |
| Workers | Configured pool | The caller only (wasm is single-threaded) | The caller only |
| Floats | Hardware | Hardware | May be soft-float: sim never uses them |
| Sound | Go mixer through oto | Browser's mixer, or the Go one | Go mixer; the I2S output is not written yet |
| Input | GLFW through kui bindings | DOM through kui bindings | TinyGo drivers writing kui events |
| Scripts | Compiled Go; interpreting runtimes in development | Compiled Go, WASM | Compiled Go, small VM |
| Memory | GBs | Hundreds of MB | 256 KiB to a few MiB |

Build tags appear only at HAL edges: GPU, display, input devices, threads. The sim, view and
renderer front end are identical everywhere.

## 22. Checklist for a new subsystem

Before a subsystem is merged, its design answers:

1. **Budget**: worst-case time per tick or frame at the design point, and how it was measured;
   and the kind of bound each loop has (section 3), with the error a proven bound returns.
2. **Capacity**: what it holds, bytes per element, where `Configure` sets the size, which encoding
   bounds the maximum.
3. **Memory owner and lifetime** of every buffer (section 8), and what happens on overflow.
4. **Sim or view**, and which commands or events cross the boundary.
5. **Determinism**: if sim, how iteration order, numbers and randomness stay deterministic.
6. **Rate**: every tick, a tier, or staggered; which entities are in its active set; how stale its
   outputs may be.
7. **Parallelism**: none, or gather/apply; what order scripts can observe.
8. **Events** it emits and consumes, and their subscription gates.
9. **Debug view**: how its state is drawn or counted in the overlay.
10. **Tests**: law or fuzz tests against a reference, allocation test, and a replay checksum.
    Sim state passes `audit.Plain` and `locksteptest.Twin`.

## 23. Glossary

- **Tick**: one fixed sim step (30 per second by default).
- **Frame**: one view update plus draw; any number of ticks per frame.
- **Sim**: deterministic game state and the code that advances it.
- **View**: everything local and visual derived from the sim.
- **Command**: the only input into the sim; replayed and networked.
- **Event**: something the sim reports to scripts and the view.
- **Def**: an immutable definition (unit type, weapon type) loaded at `Configure`.
- **Kind**: a small enum that selects engine behaviour by `switch`.
- **Handle**: a slot index plus a generation; stale handles resolve to the null sink.
- **Arena**: a pointer-free array of elements with a lifetime from section 8.
- **Active set**: the dense list of entities a system visits each tick.
- **Gather/apply**: a parallel read-only phase followed by an ordered single-threaded write phase.
- **Runtime**: an implementation of `script.Runtime`, such as compiled Go, a VM or WASM.

---

## 24. Current choices

Sections 2 to 23 bind every project at every stage. This section records the concrete choices the
current code makes on top of them. Each could reasonably change, and each names what would make us
revisit it. Changing one follows section 1 like any other change and updates its entry here.

- **Where `fix` lives.** In the engine. It moves into geometry as its fixed-point family once the
  sim's first users have settled its API; until then it changes without a second repository's
  commits and version bumps. *Revisit when* movement and grids are built on it.
- **Where the render packages sit.** `render` holds backend-neutral vocabulary (`Camera`,
  `Transform`, `DrawList`, `Poses`) and the parallel `Builder`, which allocates its chunk and worker
  tables in `Configure` and imports `par`. `render/rendersoft` is a runtime package that
  allocates its scratch in `Configure`; its name never clashes with kui's software painter, package
  `soft`, in a game that imports both. `render/raster` is a leaf, with its own error enum so that
  it imports nothing of the engine. Section 2 puts the draw list in the root package,
  which holds the error enum and the commands: `render` plays that role for rendering. Handles are
  `intrusive.Ref`, used through `arena`. *Revisit when* the root package gains handles or events:
  `render` merges into it or stays its rendering half.
- **Draw list encoding.** An item is a `uint64`: 4 bits of pass, 12 of material and 16 of mesh in
  the high half, a 32-bit slot in the low half. Limits: 16 passes, 4096 materials, 65536 meshes,
  2³² slots. One integer per item makes the sort an integer sort. *Revisit when* a transparent pass
  needs back-to-front order (that pass would reinterpret the material and mesh bits as quantized
  depth) or a game reaches a limit.
- **Draw list sort.** `slices.Sort`: pdqsort, no scratch. Measured on an i5-12400F, filling and
  sorting 10k items over 200 meshes takes 0.5–0.9 ms, and 500 items 6–9 µs. An LSD radix sort
  measured 0.17 ms at 10k and no faster at 500; it costs 8 B of scratch per item plus 16 KiB of
  digit counts. *Revisit when* a profile names the sort: at 10k visible instances it is 3 to 5% of a
  60 Hz frame. `Builder` sorts each chunk with `slices.Sort` and merges the chunks.
- **Draw list building, measured.** The cubes example on an i5-12400F, 512 slots per chunk. Each
  frame painted on every worker, then the three variants built its list in turn, so all three met
  the same clock. The table gives the median over 800 frames, as a range over three runs.
  - *Serial*: cull into one list, then `Sort`.
  - *Pairwise*: the first `Builder`, which merged the chunks in pairs, with a fork-join per round.
  - *One pass*: the current `Builder`.

  | Slots | Workers | Serial | Pairwise | One pass |
  |---|---|---|---|---|
  | 401 | any | 12–13 µs | 12–13 µs | 12–13 µs |
  | 3601 | 1 | 128–131 µs | 104–108 µs | 99–107 µs |
  | 3601 | 4 | 0.39–0.60 ms | 0.21–0.32 ms | 0.20–0.29 ms |
  | 3601 | 8 | 0.60–0.62 ms | 0.27–0.29 ms | 0.27–0.28 ms |
  | 10001 | 1 | 0.33–0.34 ms | 0.26–0.27 ms | 0.25–0.26 ms |
  | 10001 | 4 | 0.41–0.45 ms | 0.17–0.18 ms | 0.15–0.16 ms |
  | 10001 | 8 | 1.5–1.7 ms | 0.57–0.69 ms | 0.47–0.58 ms |

  Compare within a row only. The machine runs intel_pstate with energy preference `power`, which
  leaves an idle core at 800 MHz, and the thread that resumes after a fork-join often lands on one.
  The same serial code took 0.33 ms in one row and 1.7 ms in another. A pure arithmetic loop ran 5×
  slower right after an 8-worker frame than on a busy core.

  How one pass compares with pairwise in the same frames:
  - 10001 slots: 5% faster on one worker, 9–12% on four and 16–18% on eight.
  - 3601 slots: 1–10% faster. In one run whose cores kept their clock, pairwise won on eight
    workers (62 µs against 73–85 µs), because fork-joins were cheap and the heap's cost per item
    showed.
  - 401 slots, one chunk: 1–2% slower, from a fork-join with nothing to merge.

  Variants that did not win:
  - A tree of losers merged no faster than the heap. The cubes' items come in long runs from one
    chunk, which the heap serves with an early exit and a copy of the last chunk's remainder.
  - Parts of at least four chunks' worth helped at 10001 slots on eight workers and hurt on four.

  Other costs:
  - Memory: the cubes at 10001 slots on 12 workers need 14.2 KB of tables, against 1.9 KB for
    pairwise.
  - Code: on the pico, `Builder` takes 904 B more flash than pairwise.

  *Revisit when* building shows in a profile, on a machine whose cores keep their clock. The
  wait after a fork-join's last chunk is mostly the caller waking up, not helpers arriving late
  (see "`par.For` waits for every helper it wakes"). Helpers that spin or yield before they
  sleep gained nothing (see "`par` helpers sleep as soon as they find no work"). A caller that
  spins briefly before it sleeps is untried.
- **Pose interpolation.** Rotations use normalized linear interpolation (nlerp) along the shorter
  arc, which costs the same in WGSL as on the CPU. Slerp's constant angular speed buys nothing over
  one tick of motion. *Revisit when* entities turn by large angles per tick and visibly speed up
  mid-tick.
- **Software depth.** 16 bits per pixel: clip z/w in [0, 1] maps to `round(z/w × 65534)`, and 65535
  is `raster.Far`, never drawn. Depth grows away from the eye (no reversed Z). Half the memory of
  32-bit depth on a microcontroller, at the price of precision packed near `Near`, hence the advice
  to keep Far/Near small. *Revisit when* a scene's Far/Near ratio shows z-fighting; the WebGPU
  backend chooses its own depth format, where reversed Z with a float buffer is the usual cure.
- **Software backend limits.** Opaque meshes with flat or vertex colour. `Stage.Submit` draws passes
  in list order. Mesh indices are `uint16`, so a mesh has at most 65536 vertices. *Revisit when* the
  software backend needs textures or transparency.
- **The material of the software backend is a `rendersoft.Tint`.** A table of 768 B that says what a
  light leaves of each value of a channel. `Stage.SetTints` hands the stage a caller-owned slice of
  them, and an item of material n is drawn under the n-th; 0 is the mesh as it is. It is applied to
  a triangle once it is known to be in view, three look-ups for each colour. Without `SetTints` the
  key's material is ignored as before, at the price of a comparison for each item. Zombies has day,
  dusk, night and rooms with and without lamps on all that moves with it, where it kept a darker copy
  of each mesh: 2 MB less in a game. *Rejected:* a factor per item (the item is a key and a slot, and
  its sort would tell items of one mesh apart), and multiplying in the pixel loop (every pixel pays).
- **Vertex stage numbers.** The stage's scratch is 34 B per vertex of the largest mesh: 16 B clip
  position, 16 B projected vertex, 2 B outcode (17 KiB for 512 vertices). geometry's `ms3.Vec` is 16
  bytes, padded for GPU layouts, so mesh positions cost 16 B per vertex and `render.Transform`
  stores its position as `[3]float32` to stay 32 bytes. The guard band lies
  ⌊2²¹ / (16 · max(W, H))⌋ − 2 half-screens out, about 200 screen widths around a 320×240 screen,
  from `raster.MaxCoord` = 2²⁰ and 16 subpixels per pixel. *Revisit when* the rasterizer's
  coordinate range or subpixel precision changes.
- **A `Sink` takes slices.** `Fill(tris []raster.Triangle)` replaced `Fill(t *raster.Triangle)`, an
  interface call per triangle, and in `List.Paint` one per triangle and band. The stage gathers
  `Config.Batch` triangles in scratch of its own, 56 B each: 32 by default (1.8 KB per worker), 8 for a
  microcontroller (448 B). `List.Paint` hands over its whole list in one call and copies nothing. The
  triangles and their order are the same, bit for bit. User-space cycles per triangle, medians of
  synthetic scenes on an i5-12400F (bands: 27 of 768×16 pixels, most triangles outside each):

  | Per triangle → batched | Go wasm | Native |
  |---|---|---|
  | `Stage` → `List`, meshes of 12 triangles | 495 → 481 | 282 → 253 |
  | `Stage` → `List`, meshes of 192 triangles | 238 → 211 | 147 → 107 |
  | `List.Paint` → `Rasterizer`, in bands | 224 → 192 | 69 → 60 |
  | `List.Paint` → `Painter`, in bands | 120 → 114 | 38 → 36 |

  *Revisit when* the copy from the batch into a `List` shows in a profile: the sink could lend its memory.
- **Desktop and web draw with the software backend.** The WebGPU backend is deferred: what it adds
  is throughput (a CPU left free for the sim, which matters most in single-threaded wasm; effects
  heavy per pixel; energy), not capability. Its plan is kept in `local/webgpu-plan.md`. Only
  presenting uses WebGPU so far (`presentwgpu`, below). *Revisit when* a game needs BAR's scale or
  per-pixel effects, or software painting crowds the sim out of its tick.
- **Software rendering on workers, measured.** The cubes example at 960×540, 64-pixel tiles, one
  lane per worker, on an i5-12400F (6 cores, 12 threads) shared with a desktop session. Median
  milliseconds per frame, for the vertex stage plus binning and painting. *Before* is one `Stage`
  binning on one thread; *after* is `Stages` with binning per lane. Runs alternated before and
  after:

  | Scene | Workers | Before | After |
  |---|---|---|---|
  | 400 cubes, 2.4k triangles | 1 | 0.29 + 3.4 | 0.25 + 3.4 |
  | | 4 | 0.26–0.39 + 1.15–1.44 | 0.17–0.26 + 1.17–1.48 |
  | | 12 | 0.25–0.29 + 0.6–0.8 | 0.10–0.12 + 0.65–0.9 |
  | 3600 cubes, 21k triangles | 1 | 2.1 + 5.8 | 1.9 + 6.0 |
  | | 4 | 4.9–6.1 + 4.4–5.0 | 1.4–1.8 + 2.3 |
  | | 8 | 5.2–5.5 + 3.1–3.2 | 1.1–1.4 + 1.8–2.0 |

  At 1920×1080 the small scene is bound by painting: 11 ms on one worker, 3.0 on 4, 1.9 on 12.
  Before, the single-threaded vertex stage ran slower when a pool existed. The likely cause, not
  profiled: painters on other cores had read the triangle and ref buffers, so rewriting them
  missed the cache on every line. Writing a lane per worker spreads that cost. *Revisit when*
  building and sorting the draw list, still on one thread, shows in a profile.
- **Lanes split by estimated work, one `List` each.** `Stages` estimates an item's work as its
  mesh's vertices plus triangles, and cuts the list into equal shares; the example uses one lane
  per worker. Each lane's `List` has its own caller-sized buffer, so a lane given more than its
  share overflows alone: the example sizes each lane at twice its share. Pixels depend on the
  number of lanes only when a list overflows. On microcontrollers, a single-core program never
  links `Stages` or `par`, so its size is unchanged (the pico scene: 29.4 KB of flash, 40.7 KB of
  static RAM). A dual-core build (RP2040, TinyGo's `cores` scheduler) with two lanes costs about
  10 KB more flash, a second `Stage`'s scratch and one goroutine stack; it is built, not yet run on
  hardware. *Revisit when* lists overflow from imbalance, for example when clipping piles up in
  one lane: lanes would then take blocks of a shared buffer.
- **`raster.Image` is RGBA8 only.** It is a `kui.TargetCPU`, as `raster.Target` has the same
  methods (`kui.Color` is `color.NRGBA`), so world and UI paint into the same images. kui's
  `kuisoft.Image` adds RGB565 and monochrome pages for displays. *Revisit when* the world
  rasterizer must paint straight into a display's RGB565 band.
- **`par` is a copy of pute's.** The engine depends only on kui and geometry (section 2). It uses
  only the standard library and no engine types, like a leaf, but spawns its goroutines and
  allocates in `Configure`, like a runtime package. It differs from pute's in two places, both for
  TinyGo. Workers defer a method instead of a closure to recover panics: TinyGo puts deferred
  closures on the heap, one allocation per worker per `For`. And `For` re-raises a task's panic
  value as is instead of formatting it: `fmt` added about 51 KB to a pico build. *Revisit when* pute
  takes these changes, or pute's `par` moves into a module the engine already requires.
- **`par.For` waits for every helper it wakes**, including one that wakes after every chunk was
  handed out and finds no work. A version that returned once its chunks were done was built and
  measured, then dropped.
  - *Design.* Finished chunks were counted, per worker, so workers did not contend on one counter
    per chunk. Two dispatch records took turns, and a record was reused only after every helper
    sent it had let go. The tests caught all 8 seeded bugs, one of them only under `-race`.
  - *Gain.* A fork-join of empty chunks cost 5× less: 1–6 µs → 0.2–1.1 µs on 4 workers, and 19 µs
    → 3.5 µs on 12. The cubes example gained nothing measurable. `For` waited 4–11 µs per frame
    after its last chunk before the change and 3–13 µs after: the remaining wait is the caller
    waking up, which the change does not touch. That is 0.3–0.6% of a 0.8–4.6 ms frame.
  - *Cost.* About 40 more lines carrying three invariants. On the pico, 0.7–0.9 KB more flash and
    0.3–0.5 KB more RAM; on a 12-worker desktop, 1.5 KB more.
  - *Recoil.* `for_mt` (`rts/System/Threading/ThreadPool.h`) counts finished iterations, but
    `WaitForFinished` still waits until every worker has taken the task group off its queue before
    the group is reused. That wait is short because one worker spins for 30 µs before it sleeps,
    and the caller runs queued tasks while it waits (`rts/System/Threading/ThreadPool.cpp`).

  *Revisit when* a frame holds many `For` calls whose work the caller finishes before helpers
  wake, for example simulation systems over a few hundred entities each.
- **`par` helpers sleep as soon as they find no work.** A version in which an idle helper asked a
  backoff whether to spin, yield or sleep was built and measured, then dropped.
  - *Design.* The backoff had lneto's `BackoffStrategy` shape: `Config.Backoff func(idle uint)
    Wait` returned `Spin`, `Yield` or `Sleep`; nil slept at once. `For` published its helper
    seats in an atomic count that helpers claimed by compare-and-swap, and it woke only as many
    sleepers as there were seats. The tests ran under four backoffs. Mutation checks caught 7 of
    8 seeded bugs; the eighth, a helper that sleeps without a last look at the seats, was caught
    in 2 runs of 3.
  - *Fork-join.* Each worker's chunk was 2000 steps of an LCG. Variants took turns in blocks,
    one pool at a time, on an i5-12400F at energy preference `power` with a load average of 3–5.
    One poll costs 0.6 ns. CPU is the process's, from `getrusage`.

    | Idle helpers | `For`, 4 workers | `For`, 12 workers | CPU per `For`, 12 workers | CPU per round with a 500 µs gap, 12 workers |
    |---|---|---|---|---|
    | Sleep (kept) | 8.6 µs | 13 µs | 39 µs | 0.59 ms |
    | Spin 1k polls | 9.0 µs | 11.5 µs | 59 µs | 0.66 ms |
    | Spin 16k polls | 16 µs | 61 µs | 416 µs | 1.50 ms |
    | Yield 64 times | 4.2 µs | 6.6 µs | 89 µs | 2.51 ms |

    The last column includes the caller's own 500 µs of work. Spinning on every helper is
    harmful: Go has no pause instruction, so a spinning helper slows its hyperthread sibling,
    and every spinner rereads the count the caller writes. Yielding halves a back-to-back
    fork-join for 2–3× the CPU, and at 500 µs apart it gains nothing for 4×: `Gosched` wakes the
    runtime's own spinning threads.
  - *Cubes example.* 401 and 3601 slots on 4, 8 and 12 workers, 5 ms of rest after each frame.
    No variant was ahead in every row. Medians of 0.8–4.4 ms stayed within 10% of each other,
    less than the spread between runs, while yielding cost up to 80% more CPU (12 workers, 401
    slots: 9.6 → 17.8 ms per frame). A frame holds about five `For` calls, so even a free
    handoff would save under 50 µs.
  - *Cost.* About 90 more lines. On the pico, with the default backoff, 416–464 B more flash and
    32–48 B more RAM.
  - *Recoil.* One worker spins, for 30 µs; the others sleep in timed waits that grow ×1.25 from
    1 µs up to 30 ms. Its comment says the spin "has to be *short* to avoid biasing thread 1's
    workload" (`rts/System/Threading/ThreadPool.cpp`).

  *Revisit when* fork-join handoffs show above a few percent of a frame in a profile, for
  example many `For` calls under 10 µs apart. Start from Recoil's shape: one helper spins
  briefly, the others sleep. The built version, with its tests, is in `local/_par-backoff`,
  outside the repository.
- **A loop whose proven bound runs out returns `inductance.ErrBound`**, the one constant for every
  package. `render`'s split was the first proven loop; its sentinel moved to the enum, as did
  `render` and `render/rendersoft`'s configuration errors, now `ErrConfig`. `Builder.Build` clears the
  list and returns the error; the cubes example logs it and stops. The bound costs one `bits.Len`
  per shard for each split, and its check is the range loop's own counter. *Revisit when* a caller
  must tell which loop ran out: tools wrap the constant with the context, as `audit.Replay` wraps
  its errors with the tick.
- **The cubes example catches up at most 4 ticks per frame** (133 ms at 30 Hz). After a longer
  stall, such as a hidden browser tab or a debugger pause, the rest are dropped, counted in
  `Stats.TicksDropped` and printed, and the clock moves on. *Revisit when* a game needs every
  tick, for lockstep or replays (section 17): it catches up across several frames instead.
- **The state sum is a multiply-xorshift over words**: from FNV's offset basis, each word does
  `h = (h ^ w) * 0x9e3779b1; h ^= h >> 15`. Each step is a bijection of `h`, so one changed word
  always changes the sum. The shift carries high bits down; plain FNV-1a over words does not, and
  there a flip of bit 31 in two words cancels out (a test row). It uses only 32-bit multiplies.
  - Measured on the i5-12400F: 2.6 GB/s, so 0.4 µs per KB, and 6.2 to 6.9 µs for zombies' 16 KB
    world.
  - Estimated on an RP2040: about 10 cycles a word, so 330 µs for 16 KB at 125 MHz. It is not
    measured, as there is no hardware to time it on.

  *Revisit when* a state passes a few MB, or summing every tick shows in a profile: sum sections
  on workers, or sum every few ticks.
- **64-bit fields are banned from state** (section 8), because their alignment, and so the
  struct's layout, differs between 32- and 64-bit targets. A 64-bit value is two words, low first,
  as `rng.PCG32` is a `[2]uint32`. *Revisit when* games need them often: `audit.Plain` could
  accept them at offsets that are multiples of 8, in structs whose size is too.
- **The lockstep kit, measured.**
  - `Watch.Observe` copies the state into its previous one after the checks run. That copy takes
    140 to 230 ns for 16 KB on the i5-12400F.
  - On a pico, `Log`, `Watch`, `Ring` and `Sum` add 2.2–2.3 KB of flash to a scene stepping the
    toy sim. Their RAM is the buffers the caller sizes, 6.0 KB in that scene:
    - a 4 KB log, drained as it fills;
    - a 64-entry ring, 512 B;
    - 32 findings, 512 B;
    - one copy of the toy's 844-byte state (204 B before its targets moved into an arena).
  - A log, a finding buffer or a ring that is full drops the record and counts it (section 8).

  *Revisit when* a state is large enough that the copy shows: checks would then read the
  previous values they need from the sim's own fields, and `Watch` would keep no copy.
- **The log is not compressed.** An hour of the toy at 30 Hz, with two honest players, is 1.24 MB:
  - 106k input records with 8.0 bytes of payload on average, 0.85 MB, plus 3 bytes of framing
    each, 0.32 MB;
  - a sum a second, 7 B, is 25 KB;
  - a keyframe a minute, 853 B, is 51 KB.

  Findings add 15 B each: an aimbot and a wallhack flagged 15.5k times add 0.23 MB. Inputs already
  carry only what changed (below). *Revisit when* logs show in storage or bandwidth: a general
  compressor over the blocks a log drains.
- **Handles are 8 bytes**: a 32-bit index and a 32-bit generation. The LAOT's LIFO freelist is then
  safe (section 9), and an arena can hold 2³² things. kui packs 24 and 8 bits into 4 bytes.
  *Revisit when* commands carry many handles on the wire (section 17): a packed handle needs FIFO
  reuse.
- **A thing costs 24 bytes plus its value**: five links and a generation as words, and the kind.
  Kinds are 32-bit, so a `Thing` holds no padding (section 8). The toy's 12 targets of 20 B take
  572 B with the null sink. *Revisit when* arena memory matters on an MCU: 16-bit links would halve
  the overhead and cap an arena at 65535 things.
- **intrusive's safety, measured.** Measured against its HEAD on the i5-12400F, the minimum of 9
  runs on one pinned core:

  | | Before | After |
  |---|---|---|
  | `New` and `Delete` of one thing | 8.8 ns | 11.0 ns |
  | `All` sweep | 3.5 ns per thing | 3.6–3.8 ns |
  | Tree walk | 11.3 ns per thing | 11.9 ns |
  | Build and delete a 1k tree | 32.8 ns per thing | 36.2 ns |

  The cost comes from three places: the header behind a pointer, the range check that sends a bad
  link to the sink, and the bounded loops. Deleting a subtree no longer recurses. It walks down
  first children and back up, freeing in the order the recursion did. The recursive version
  overflowed TinyGo's stack on a 50k-deep tree.

  On a pico, intrusive, `arena` and the toy's move to them add 2.9 KB of flash to the toy scene.
  *Revisit when* a profile names arena walks: a walk that resolves each node once, as intrusive's
  `AllChildren` TODO says.
- **The graveyard searches itself.** `Kill` and `Dying` scan the dying list, walking up the
  ancestors: O(k²·d) for k kills in a tick at depth d.
  - Measured: 37.6 ns per thing to make, kill and flush 32 things in a tick.
  - A list's `Add` and `Remove` take 3.6 ns.

  *Revisit when* ticks kill hundreds: a dying bit in the entity, as Recoil's units carry `isDead`.
- **A tick without an input record is decoded from no bytes.** For `lockstep.Decoder` that is a
  tick with nothing new: the controls held and no commands. A tick in which no control changed and
  nothing was given costs no log bytes, and a replay steps it as the live game did. Before inputs
  held their controls, `Replay` stepped such a tick with the zero input, which for a game with held
  controls lets go of every button. A replay ends at the log's last record, so a host closing a log
  logs a sum of its last tick; zombies does.
  - Zombies, moved onto `lockstep.Input`: an hour at 60 ticks a second, 6 bots in 8 seats, logs
    10.0 MB, against 12.1 MB with its own codec, which wrote 5 B for an unchanged tick.
  - With controls changing at 30 Hz it logs 6.2 MB, against 8.0 MB.
  - With nobody touching anything, inputs fall from 653 KB to 3.9 KB, and the 1.8 MB left are
    keyframes and sums.

  A lost record looks like an idle tick; the replay then fails at the next sum. *Revisit when* a
  tool must tell a lost record from an idle tick before that sum.
- **Commands are 16 bytes.** Fixed, so they sit in arrays and in the state, and a script runtime
  or a WASM module writes them with no binding per game. In zombies' shape, a console edit grows
  from 12 to 16 B. A changed control shrinks from 10 to 8 B, because joining and leaving become
  commands instead of 2 bytes of flags in every control. *Revisit when* a kind needs more than 12
  bytes of arguments, or commands dominate bandwidth: varint arguments.
- **The engine's kinds are 0 to 15.** Four are used: none, and join, leave and back, which name a
  seat in `Args[0]` and come from the host alone. Join forgets who held the seat; back returns it
  to the player who left it, with what the sim kept of them, as a reconnect needs. Back is the
  engine's so that a player cannot send it, and so that netcode can give join, leave and back on
  connecting and dropping, for any game. A back to a seat the sim never had a player in, or has
  forgotten, is a join, as the host cannot always know what the sim kept. Zombies had added a game
  kind for it; moved onto back, its state, log and broadcast stayed byte for byte the same, and 19
  lines became 10. *Revisit when* the engine needs more than 16, such as for reloading scripts or
  changing speed.
- **Events are the game's type, kept beside the state.** Nothing in the engine emits events yet, so
  the engine has no event type: zombies' 12-byte event fits its 8-bit slots and positions, where an
  engine event with two handles would be 32 bytes. Moved beside the state, its 770 bytes leave
  zombies' 44 KB world, which changes its layout and checksums once; after that, an event added for
  a new sound changes neither. Cost did not decide this: in zombies it is under 1% of a tick either
  way, a 44 KB copy taking 1.6 µs. AGENTS.MD did (section 13.1). *Revisit when* an engine system
  emits events or scripts subscribe: the root package then gains `EventKind` (engine kinds below
  16, as commands have), `Event` and the subscriber lists. Zombies' port: its world is 43,692 B,
  `Step` took 5.13 µs at the median before and 5.09 µs after, and the copy of its previous world
  1.45 µs and 1.43 µs, both within noise, with no allocation. Its checks take the sim that was
  stepped; a replay test finds the 59 snaps found live, and none when the checks read another sim.
  Its bot game sums alike on native, wasm, 386 and TinyGo after the port.
- **Controls are coded whole per seat, named by a bit set.** A control that changed is written
  whole; when all did, the set is left out.
  - In an hour of the toy, an honest pair averages 8.0 B a tick, as both 4-byte aims move most
    ticks, against 8 B before the toy moved onto `lockstep.Input`.
  - Two watchers, which never stop turning, log 5% more than before: they pay a byte of flags each
    tick.
  - An aimbot that rests on its target logs 13% less.
  - Encoding 8 seats with 2 changed takes 46–82 ns, and decoding 75–148 ns, on the i5-12400F. Its
    clock swings 5×; within a run, decoding costs about 1.4× encoding.
  - In zombies, 8 seats with its 8-byte control, encoding takes 25–43 ns a tick, against 28–35 ns
    for its own codec. Decoding takes 30–60 ns, against 12–19 ns; where the difference goes is not
    yet measured. Zombies' tick broadcast carries the same payload, which shrank it from 109 B to
    48–73 B.

  *Revisit when* logs show: code each field against the one before, as aims change and buttons
  mostly do not.
- **Decoding is strict.** The decoder refuses:
  - a seat set naming no seat, or every seat;
  - a seat whose control did not change;
  - an overlong count.

  It costs a comparison per changed seat. It buys a fuzz test that every accepted payload encodes
  back to itself, run on 24.6 million inputs a minute, and logs whose bytes a running hash can sign
  later. *Revisit when* the comparison shows in a profile.
- **An inbox holds at most 64 controls, each at its number's place.** Which wait is a `uint64` of
  bits, so a repeat costs a test, a late control fills its gap, and a pop finds the next with one
  instruction. An `Inbox` is 56 bytes plus its ring. Zombies chose a ring of 64 controls, 4 KB for
  its 8 seats, so that a second of controls that comes at once still folds without a loss. A put
  and a pop take 12–14 ns a control on the i5-12400F, whatever the depth; `Pacer.Due` takes 3–4 ns.
  Moved onto them, zombies' server measured:
  - receiving a control: 0 allocations, 39–57 ns, the same as before within noise;
  - a tick of 8 seats: 10.3 µs median, against 11.0 µs; its one allocation is the outgoing tick,
    for the outbox to remove;
  - time between ticks over 50 s: with a `time.Ticker`, p50 17.08 ms, max 33.26 ms, and 4 intervals
    under 8 or over 25 ms, where the loop found a tick not due by a hair and ran two next time;
    with the `Pacer` and a timer, p50 16.50 ms, max 17.86 ms, and none;
  - a flood: the old rule cut a peer off at 136 controls waiting, so a server stalled 2.3 s sent
    honest players away. Zombies now cuts a peer off at 1024 dropped controls, 17 s worth.

  *Revisit when* a game needs more than about a second of backlog at 60 Hz.
- **Catch-up is the game's.** `Inbox` gives what waits; folding a backlog and letting go of a silent
  seat's buttons are rules of game feel. Zombies takes one control a tick, folds all but 2 of more
  than 5 waiting by OR-ing their buttons, and lets go of buttons after 20 ticks without a control.
  Since 2026-12-28 those numbers are in a kit that shooters share outside the engine, with how to fold
  and to let go as methods of the game's control. *Revisit when* a game that is no shooter repeats
  them: they become a tier of `lockstep` above `Inbox`.
- **A full inbox drops the oldest.** A held control matters most when new, and a flooding peer
  drops only its own controls. Recoil drops a flooder's oldest waiting packets the same way.
  *Revisit when* a game needs every control, as a turn-based one does.
- **After a stall the pacer starts again from now.** Zombies did so past 1 s; Recoil keeps 200 ms
  worth and drops the rest. Starting again spares the players a fast-forward through what they
  missed. *Revisit when* players see the jump.
- **The engine has no load meter yet.** Zombies, the one game, is a shooter: its sim takes 7 µs to
  0.3 ms a tick, under 2% of a desktop core at 60 Hz, its slow peers fall behind from drawing,
  which its automatic resolution adapts, and they catch up alone. It will not slow everyone
  (section 17). *Revisit when* a game that waits for its peers, such as an RTS, has a sim share
  past about 60% of wall time on its slowest target, Recoil's median target: then the meter goes
  in `lockstep`, and the game builds the rest.
- **Prediction is the game's, for its own entity.** The engine keeps the controls not yet taken
  (`Pending`, 568 B for zombies, 8 ns to push one and trim an ack). Rollback over `Machine` would
  keep a second state (44 KB for zombies), step the whole world again about 7 times per confirmed
  tick at a 100 ms round trip, which zombies' tick costs of 25 µs to 0.3 ms make 1–13% of a core at
  60 Hz, and fire the effects of each predicted tick again. On zombies' port no correction was over
  1 mm in 7,728 frames that played a tick, as before, and its frames played 0 ticks 20,496 times and
  1 tick 12,966 times, as before; that was localhost in the lobby, so it shows no regression and
  says nothing of a bad network. *Revisit when* a game needs other entities' reactions predicted:
  its view must then play the effects of a tick stepped again only once, telling them apart by
  tick, kind and subject (section 13.1).
- **The host writes each message once.** One `Stream` with a reader per peer, rather than a copy per
  peer: zombies' 8 peers would otherwise hold 8 copies of every tick. A tick to 8 readers costs
  80–110 ns: one copy, a scan of the readers for the oldest place, and a header read per reader. A
  reader is 16 B. On zombies' port the server's tick went from one allocation of 96 B to none, and a
  server with 6 clients from 255 to 248 allocations in 36 s. Its rings are 512 KB at the server and
  256 KB in each client, so the live heap of that test grew from 1.7 to 4.1 MB: the old queues were
  smaller while empty and grew under lag. Zombies' writers copy each message out under the lock,
  some 50 B, and call `Done` before sending, so that dropping a peer stuck in a write never lets a
  `Put` overwrite what it sends. *Revisit when* peers need different streams, as with interest
  management: then a stream per kind of peer.
- **A full stream refuses the new message.** Every message stays for every open reader, as a hole
  would break the deltas of the ticks; the host then drops or snapshots `Slowest`. With nothing
  held the stream starts again at 0, so a message as large as the ring always fits then. The limit
  is bytes, not messages: zombies dropped a peer that never reads after 1,022 idle ticks with its
  old queues and after 13,336 with the stream, which it estimates at 90 s in a fight; with a socket
  under it, its 10 s write timeout comes first. *Revisit when* a transport resends: positions
  would then serve as its acks.
- **Pending holds at most 64 controls, as an inbox does.** The host keeps no more waiting, so older
  ones could only be replayed wrongly. *Revisit when* the inbox's limit moves.
- **The log and the outbox both hold tick inputs.** The log is drained to disk; the outbox frees a
  message once every peer has read it. Sharing one buffer would tie the two lifetimes together.
  *Revisit when* a host's memory cannot hold both: then peers read the log's records.
- **A log vouches for the state, not for every byte of it.** Replay checks each sum and keyframe
  against the state it replays. An altered input whose effect is gone by the next sum therefore
  goes unnoticed. In zombies, flipping one bit of a yaw that the next tick overwrites does this,
  and the tracking check reads yaws as evidence. Finding records are not checked either: a replay
  recomputes them. A running hash of the log's bytes, written with each sum, would cost 4 B a sum.
  It would catch accidents and careless edits. It would not catch a deliberate edit, because the
  editor can recompute the hash. *Revisit when* logs are signed: sign that running hash at each
  sum, so that a signature covers every byte before it.
- **Grid rules: heights in `fix.Q`, four gates.** `Full` is `fix.Max`, a wall to every body and ray;
  a lower height stops every body and the rays passing below it. A `Rule` is 8 B, so zombies' 15
  kinds and 2 classes take 240 B. Four gates cover zombies' two, doors and planks. Streamed worlds
  keep kinds in chunk state, because each chunk would number its own doors. *Revisit when* a game
  needs a fifth gate, or a cost per cell rather than a height.
- **`Slide` keeps the old coordinate on a blocked axis**, as zombies does. It does not move flush
  to the wall: the body stops short by less than one tick's move. It clamps each axis's move under
  a cell, so no move passes over one. *Revisit when* a game shows the gap, or moves faster than a
  cell a tick: move flush, or sweep.
- **The walker is exact for every direction.** Zombies treats a direction below 1/256 on an axis
  as no movement along it. A ray at 0.2° then stays in its row for 1000 cells. `Walker` instead
  holds a distance it cannot reach at 2^30, past any ray's limit, so it is exact for every nonzero
  direction and never overflows. That costs one `min` per axis at `Start`. It keeps fix's rounding
  to nearest.
- **`march` steps a copied `Walker` with `Next`.** Against the same loop on locals, measured on the
  i5-12400F in alternating blocks, it costs 1 to 4% more. That is within the 10% the plan allowed,
  so the step logic exists once. It reads cells inline: `(*Cells).top` costs 110 against the
  inliner's budget of 80, and calling it per cell cost 26 to 32% in zombies' own loop.
  - `Query.Ray` runs at 1.04 to 1.07 times zombies' ray when that ray makes one call per cell.
    Zombies makes two, `solid` and `top`, so the engine's ray is the faster.
  - A loop written as one function with the cell read inline runs 1.55 times faster than
    `Query.Ray`. A quarter of that gap is `Start`'s stores, and the rest is the call into `march`
    and the registers it spills.
  - A branchless step was 7 to 11% slower.

  *Revisit when* rays show in a profile: a flat cell index, with steps counted per axis and no
  `x, y`, would shed live values from the loop.
- **Crossing a chunk costs about 110 ns at the slow clock (about 20 ns at full clock).** Rays over
  strips 8 cells wide, crossing 0.84 strips each, took 16 to 19% longer than over one grid: a call
  into `march` and a copy of the walker per crossing. Over chunks 32 wide, a ray crosses a quarter
  as often, for about 5%. *Revisit when* the chunk tier is built: measure it there.
- **No batch queries, but `Walker.Restart`.** Batches of rays from one point, of sights from one
  point, and of slides of one body gained 0 to 2% over calling the single query in a loop. Each
  item's work is its own cells, with nothing shared to hoist, so they were removed. `Restart`
  places a walker on a parallel line and keeps its distances per cell. That takes 0.47 of
  `Start`'s time, and `Walk` uses it for the rays across a wide body. A round body costs 2% more
  than a box at a third of a cell and 21% more at three cells, in `Fits` and in `Slide`.
  *Revisit when* SIMD is in reach. Go 1.26's `simd/archsimd` has no gather, so packets of rays
  wait. A batch would then return as `Rays(dist []fix.Q, from, dir []fix.Vec2, h, slope, limit
  fix.Q)`. SIMD fits whole rows of cells, which suits flow fields and per-class planes resolved
  from kinds by byte table lookup.
- **`Walk` is the cheap test, as zombies' is.** It casts rays less than a cell apart, a unit inside
  the body's sides, and requires a fit at the end. It does not test the cell a ray starts in: a
  box moving diagonally starts its outer rays past its corners, and testing those cells refused
  paths that moved away from a wall. Moves under a quarter of a cell need only the fit at the end.
  *Revisit when* monsters catch on corners that `Walk` passed: sweep the body exactly.
- **Flow fields: `uint16` distances, two metrics as two methods.** `Field` holds only the
  distances, (w+2)(h+2) of them with a closed border, 2 B per cell of state. `Search` holds the
  scratch: a byte plane of open cells and a queue of `uint32` indices.
  - `SpreadSides` is zombies' breadth-first search, 5 B of scratch per cell. On zombies' map,
    `Resolve` and `SpreadSides` together take 0.88 of zombies' own refresh and give the same
    distance at every one of its 4519 reached cells. The search alone matches the scratch
    prototype's speed.
  - `SpreadOctile` steps 2 to a side and 3 to a corner it does not cut, by Dial's buckets: a ring
    of 4 queues, 17 B of scratch per cell. It costs 2.7 times `SpreadSides` on zombies' map, and
    4.8 times on a map of scattered single-cell walls, where more cells are queued twice. It runs
    at 1.05 of the prototype's time: separate bucket slices saved 6.5%, and working out the step
    distances once per distance saved 2.5%.
  - Distances stop at 65534. Saturating them costs octile about 5%, and spares a second loop for
    paths past 32k steps.
  - `Downhill` takes 6.7 ns at the slow clock.

  *Revisit when* a game needs terrain costs: Dial's buckets take weights, as one more method.
- **One refresh is one call, as Recoil's searches are.** Neither Recoil nor BAR splits a search
  across frames. Each search runs whole, on a worker, and results are applied in a fixed order
  (`Recoil: rts/Sim/Path/QTPFS/PathManager.cpp`). What they spread over frames is many small
  jobs: repairs after map damage at most 16 sectors a frame, and repaths over 30 frames. Here,
  several fields go on different ticks with section 10's offsets, or on one tick through
  `par.For` with a `Search` per worker. Splitting one search would make its plane, queue and
  cursor state, 7 B more per cell. *Revisit when* one refresh passes about 1 ms, near 500k cells
  for sides or 200k for octile at full clock.
- **`Resolve` reads the whole grid each refresh.** It is a fifth of a sides refresh on zombies'
  map, and 1.6 times the prototype's pass over booleans, because it reads kinds, rules and gates.
  *Revisit when* it dominates, for example many fields over one large plane: `Search` would keep
  its plane and resolve only rectangles marked dirty, as Recoil's damage queue does. SIMD fits it
  too: `PermuteOrZero` maps 16 kinds a row at a time when nothing is gated.
- **Distances, not directions.** `Downhill` works out the way at each call: 8 reads. *Revisit
  when* thousands of agents read one field: a plane of directions keeps the signature.
- **A field covers one rectangle.** A streamed world would resolve its window chunk by chunk.
  Worlds larger than a window need a field per sector with portals between them, as Supreme
  Commander 2 does. *Revisit when* the chunk tier is built.
- **Physics is laws, not a game.** `physics` holds units and the laws between them: energy,
  momentum, weight, turning (inertia, angular momentum, centripetal force), drag, blast scaling, the
  pressure of a blast (after Kinney and Graham) and its loudness in decibels, materials.
  `physics/ballistic` holds rounds, their filler and fragments, flight with drop and drag, and the
  plates that stop them. `physics/materialconst` holds what is known of real materials: data sheets
  of solids, and the densities of air and water and the speed of sound in air. None knows health,
  classes or stagger: a game turns energy and what passed a plate into those (zombies' `shooter`). A
  collision there is only what two bodies exchange (`Stick`, the inelastic one); finding who hits
  whom stays in the sim and `grid`. Recoil has none of it: a weapon deals one damage per armour
  class, and its projectiles fall with gravity and feel no drag. Measured by zombies on the
  i5-12400F, wall time: `Flight.Step` 68 ns, `Drop` 14 ns, `Behind` 8 ns, `Flesh.Slows` 6 ns and
  10 for a pointed bullet. *Revisit when* a second game uses them: what only one game uses goes
  back to it.
- **Data sheets in small integer units, motion in `fix.Q`.** Named types: `Mass` (mg, `int32`),
  `Length` (µm), `Area` (µm²), `Energy` (mJ, `int64`), `Inertia` (g·mm², `int64`), `Pressure` (Pa,
  `int64`), `Density` (g/m³), `Areal` (g/m²). Speeds, spins, distances, forces and momenta are
  `fix.Q` in m/s, rad/s, m, N, N·s and N·m·s, as they come from the sim and go back to it. *Revisit
  when* something heavier than 2 t or longer than 2 km needs a data sheet.
- **Float64 only in `physics.Material`, its sheets in `physics/materialconst`, and
  `ballistic.Armour`.** They work out armour limits from material properties; a game writes the
  results down as integers, and a test compares them within 3%. A lockstep sim must not call them:
  the Go spec lets a compiler fuse `x*y + z`, which arm64 and `GOAMD64=v3` do and 386 and wasm do
  not, so two machines may differ by a bit. *Revisit when* a game has to work out armour at run
  time, for example from mod data: then the formulas move to `fix`, or every product is rounded with
  an explicit `float64(…)` and tables are checked by hash on 386 and wasm.
- **Physics saturates.** Overflow gives the largest value, never wraps or panics, as data sheets
  may come from mods (`MulDiv`, `Root`, `Momentum`, `Sheet` are tested at their limits).
  *Revisit when* a caller needs to tell a saturated result from a real one.
- **One drag coefficient per round.** `Flight.Step` takes the relaxation length per step, so a
  caller may vary it with speed. *Revisit when* a game shoots beyond about 600 m, where drag near
  the speed of sound matters: then a table by Mach number.
- **Desktop present path: WebGPU, and a GL 3.3 core blit for the cubes example.** `presentwgpu`
  shows frames as section 14.6 says. `presentgl` uploads the image into a texture with
  `TexSubImage2D` and blits it with `BlitFramebuffer`, nearest filtering, flipping y: one copy of
  4 B per pixel per frame, no overlay, no smoothing. *Revisit when* the cubes example moves to
  `rendersoft.Screen`: `presentgl` goes.
- **Web present path: WebGPU, then a 2D canvas.** `presentwgpu` uploads the world with
  `WriteTexture`, which copies nothing in JavaScript when the page exposes the wasm instance as a
  global `wasm`. Without WebGPU, `presentdom.Screen` copies the world into a `Uint8ClampedArray`
  with `js.CopyBytesToJS`, puts it on an offscreen canvas and draws that scaled: two copies of 4 B
  per world pixel per frame. `Compose.Grey` blends a rectangle over the world before it is scaled:
  in Chrome with the canvas on the CPU, on a screen of 1080 lines, that adds 1.1–1.5 ms at 432 lines
  and 3.1–3.8 at 720, where blending it over the scaled picture took 6.6–8.5. With WebGPU it is
  not to be measured (216 µs a present with and without). `presentdom.Canvas` keeps the old path, the canvas's own size and CSS
  scaling, for the cubes example. *Revisit when* the canvas copies show in a profile of a browser
  without WebGPU.
- **WebGPU enters through presenting.** `presentwgpu` uses `github.com/oliverbestmann/webgpu` at
  PR #27, `v1.38.2-0.20261223213247-94cc0f978330`: wgpu-native through cgo, its static libraries
  shipped in the module, and the same API over `navigator.gpu` in wasm. It is the first piece of
  the WebGPU backend (`local/webgpu-plan.md`): device, textures, WGSL. Only `bindings` requires it;
  the core stays free of cgo. In the browser, `RequestAdapter`, `RequestDevice` and `Poll(true)`
  block, so they are never called from a JavaScript callback. Measured on the i5-12400F with its
  Radeon, waiting for the GPU each frame: a 768×432 world shown on a 1920×1080 screen takes
  0.29–0.37 ms, and 0.45–0.49 ms with the FXAA pass. The tests compare against the CPU on a
  headless device, natively and in headless Chrome (`--headless=new --enable-gpu
  --ignore-gpu-blocklist --enable-features=Vulkan` gives the real GPU; without Vulkan there is no
  adapter, or SwiftShader with `--enable-unsafe-webgpu`), and skip without an adapter. A frame
  allocates nothing natively; in the browser the wgpu package allocates in its calls into
  JavaScript, 37 times a frame. In the browser the surface takes the canvas format
  `navigator.gpu.getPreferredCanvasFormat()` names: Chrome on Linux prefers `rgba8unorm` and copies
  every frame of any other. *Revisit when* `renderwgpu` is built: it draws into the world texture
  and the upload goes; or when the pin's PR is merged upstream.
- **Zombies on `rendersoft.Screen`, measured (v183).** i5-12400F with an RX 6800, headless Chrome 159,
  1920×1080 window, one wasm thread, the machine loaded by another program on about 6 cores, so
  only differences count. ms per frame, mean of a turn in a fight indoors:

  | | 432 lines | 720 lines |
  |---|---|---|
  | Before: own `putImageData`, enlarge to 720 lines, HUD in the picture | 31.4 | 53.6 |
  | `presentdom.Screen` | 24.8 | 55.3 |
  | `presentwgpu.Screen` with FXAA | 24.8 | 55.8 |
  | of which: vertices 3.5, raster (`List.Paint`) 15.0 / 37.8, clear 1.1 / 3.1, fog and light 2.5 / 7.2, HUD and `Overlay` 1.0, `Present` 0.86 / 1.9 | | |

  Before, the enlarge cost 6.4 ms at 432 lines and the copies 1.6 ms. FXAA adds 0.01 ms of CPU to
  `presentwgpu.Present` and 5.9 ms to `presentdom` at 768×432 (18 ns per pixel), so zombies turns
  it on by default only with WebGPU. At 720 lines nothing is gained: the HUD is now drawn at the
  window's 1080 lines. The overlay is sent in bands of 16 lines that changed. `List.Paint` is 60
  to 68% of the frame: the rasterizer is where the browser's time is. Desktop, hidden 1280×720
  window: `Present` 0.68 ms on X11 and Wayland.
- **Edge smoothing is a pass at presenting, FXAA's way, not coverage in the rasterizer.**
  Coverage AA in `raster` would need a coverage value per edge pixel, blending into the depth-tested
  band, and sorting or a second pass where triangles meet; it costs every pixel of every triangle
  and changes what the rasterizer is. A post pass touches only the finished picture and runs on
  the GPU when there is one. `raster.Antialias` is FXAA in integers: luma `(77r+150g+29b)>>8`, an
  edge where the range among a pixel and its four neighbours passes the contrast (1/12, and 1/8 of
  the brightest), its direction from second differences, a walk of up to 8 pixels each way to the
  step's ends, a blend by the distance to the nearer end and a subpixel term. Measured at 768×432
  over 240 shaded triangles, 14% of whose pixels are edges, single-threaded:

  | Part | Native, ns per pixel | wasm (node), ns per pixel |
  |---|---|---|
  | Luma | 1.1 | 2.1 |
  | Copy and contrast test, no edges | 2.8 | 6.4 |
  | Whole pass, 14% edges | 10–13 | 18–21 |

  An edge pixel costs about 50 ns native and 85 ns in wasm: nine lumas and the walks. The first
  version read every luma through a closure with clamps and took 23 and 60 ns per pixel. On the
  `presentdom` fallback at 432 lines the pass costs 3–7 ms a frame in wasm, which is why it is a
  setting. *Revisit when* textures or alpha-tested sprites arrive (FXAA blurs their insides too), or
  the world is drawn on the GPU, where multisampling replaces the pass.
- **No workers in wasm.** Go's wasm has no threads (`GOWASM` offers `satconv` and `signext`), and
  TinyGo's uses asyncify. Painting in Web Workers would mean a Go instance per worker and copying
  bands between them. The browser frame instead moves its scaling and smoothing to the GPU.
  *Revisit when* Go's wasm gets threads, or the world is drawn on the GPU.
- **The host owns the screen's size; `rendersoft.Memory` is the reference.** Both presenters had
  `Resize`, so it joined `rendersoft.Screen` (section 20), and zombies dropped the interface it had
  written for it. The host sets the window's or canvas's size and tells the screen, so the size
  has one owner, as lneto's stacks are given their NIC. `rendersoft.Memory` composes as the GPU samples:
  nearest takes the pixel under each screen pixel's centre; linear blends the four around it with
  weights in 256ths; the overlay blends with alpha in 255ths, rounded. Measured against it,
  `presentwgpu` is exact for nearest and within 1 for linear and the overlay, and `presentdom`
  within 2 (the canvas keeps premultiplied pixels and blends in its own precision). Zombies wrote
  the first one, for still pictures. *Revisit when* a microcontroller display presents frames: it
  composes band by band, which `Memory`'s whole frame does not.
- **The overlay is an image.** `rendersoft.Screen.Overlay` takes a `raster.Image` the screen's size, so
  any painter, `ui/uisoft.Overlay` or a game's own, fills it, and only the rows that changed are
  uploaded. *Revisit when* a game wants its UI on the GPU: a `kui.Painter` with kuiwgpu on
  presentwgpu's device, once kuiwgpu uses wgpu's heapless API.
- **UI through kui's root, painted where it changed.** The core imports only kui's root; kui
  gained `Painter`, `PainterCPU`, `TargetCPU` and `Diff` there, and `kui2go/kuisoft`, moved from
  kui-use, which was never published. `ui.Router` is 4 bytes and one `Taker` call per pointer or
  key event. `ui/uisoft.Overlay` holds the overlay (4 bytes per screen pixel), a copy of the
  last list (44 bytes per command and its text) and 16 damage regions, the caller's or made once;
  `Paint` allocates nothing. A HUD shaped as zombies' at 1920×1080 (40 lines of text, 6 bars, a
  crosshair) with one number changing per frame costs 0.30 Mcycles natively and 1.2 Mcycles in
  Go's wasm and sends 30 rows; repainting everything, as a HUD drawn by hand each frame does,
  costs 18 and 42 Mcycles and sends 1,080. A whole repaint goes to blending through
  `raster.Image.Span` (44%, its `over` divides by 255), clearing the image (21%) and sending
  rows (23%); it happens on the first frame, a resize or a new screen. Under TinyGo, kuiscene
  allocates per frame (32 allocations in its widget frame test), which the core never links.
  *Revisit when* resizes or new screens come often enough for whole repaints to show in a
  profile, or a game wants its UI on the GPU.
- **The rasterizer, measured.** Single-threaded at 768×432 on the i5-12400F, in user-space
  cycles (section 18). `Flat`, `Smooth` and `FlatNoDepth` fill 240 random triangles about a third
  of the screen on a side. `Busy` is shaped as a busy indoor view of the zombies game: 8,800
  triangles, 30% of them covering no pixel, 83% of the pixels in the 7% larger than 256, the
  screen covered 3.5 times, 1.3 of which pass the depth test.

  | Benchmark | Native, before → after | Go wasm, before → after |
  |---|---|---|
  | Flat colour, depth tested, cycles per pixel | 21 → 17–18 | 59 → 48–52 |
  | Vertex colour, depth tested, cycles per pixel | 31 → 25–29 | 73–79 → 63–68 |
  | Flat colour, no depth, cycles per pixel | 13 → 13 | 44–45 → 38–43 |
  | `Busy`, million cycles per frame | 24.3 → 20.5 | 59 → 45–49 |

  TinyGo's wasm runs `Busy` in 11 ms before and 7.3 ms after, 1.6 times as fast as Go's. Go's wasm
  turns every signed 64-bit division into a call to `runtime.wasmDiv`, for MinInt64/−1, and its
  calls are dear. Before, `Busy` spent 46% in `Smooth`'s per-pixel loop, 17% in `span`, which
  divided three times per row, and 15% in `Flat`. Kept, each exact (a differential test against the
  old rasterizer compared every pixel and depth of 4,000 random scenes, in bands and tiles):
  - Rows walk each edge by a quotient and a remainder, with no division and no branch on the
    carry. Branching made it 11% slower than dividing: the carry follows the slope, which no
    predictor learns.
  - `floorDiv` divides unsigned, one instruction in wasm: 3%.
  - The depth test is a loop of its own over a chunk, and `Smooth` shades only the runs that
    passed. 63% of zombies' depth tests fail. A chunk whose ends round inside the depth range
    skips the clamps, and a hidden chunk makes no call to the Target.
  - A shaded pixel is one 32-bit store, and loops are sliced so that the compiler drops their
    bounds checks. These two and the clamp-free depth loop save 10% in wasm and 12% natively.
  - `Reset` clears depth by doubling copies: 0.26 ms becomes 0.012 ms in wasm.
  - Found later by the session that attributes zombies' picture, whose level is 45 to 65% of a
    frame at 720 lines, nearly all in `Smooth`: a chunk whose every pixel passes is one run, with
    no scan for runs, and a run whose colours round inside [0, 255] at both ends is shaded without
    clamps. Zombies' hall went from 109.7 to 82.7 million instructions. Here, both together and
    each alone, instructions per pixel of `Smooth` natively: 135.7 before, 128.8 with the one run,
    124.0 with unclamped shading, 117.1 with both. In Go wasm `Smooth` goes from 22.6–23.2 to
    20.3–21.1 million cycles a frame and `Busy` from 186.6 to 180.9 million instructions; TinyGo
    natively, 10% fewer instructions for `Smooth`, 3.5% for `Busy`. Unclamped shading alone had
    shown no gain in wasm by wall time, the reason it was dropped at first; counted, it saves
    instructions everywhere.

  Measured and not kept: planes made at the first row with pixels (no change), one loop that finds
  runs while it scans (9% slower), and `GOWASM=satconv,signext` (no change). An opaque fast path in
  `Image.Span`, skipping the blend when alpha is 255, measured no faster in wasm, interleaved
  (15.05 against 15.56 ns, 15.37 against 15.47, 15.17 against 15.35), and was not kept.

  In zombies, its band as the Target and the same frozen fight, interleaved. Milliseconds per
  frame, before → after; instructions in wasm repeat within 3%:

  | | 432 lines, indoors | 432 lines, square | 720 lines, indoors | 720 lines, square |
  |---|---|---|---|---|
  | Paint benchmark, Go wasm | 14.1 → 8.9 | 7.9 → 6.2 | 31.6 → 20.8 | 17.8 → 12.9 |
  | Paint benchmark, native | 5.3 → 3.7 | 3.2 → 2.5 | 12.0 → 8.2 | 7.3 → 5.9 |
  | Chrome, rasterizer stage | 14.1–14.3 → 9.2–9.9 | 12.3–12.7 → 10.5–10.9 | 30.5–31.5 → 19.1–20.1 | 25.0–25.4 → 17.6–17.8 |
  | Chrome, whole frame | 20.8–21.0 → 16.1–17.4 | 18.6–19.0 → 17.9 | 42.5–44.6 → 30.0–31.2 | 38.3–39.2 → 29.1–30.9 |

  "Automatic" still settled at 216 lines in that heavy fight, at 12.7 and 10.9 ms where it had
  ended at 15.0 and 15.1. *Revisit when* a profile names `Span`, a microcontroller profile names
  int64 arithmetic, or Go's wasm gets threads.
- **Pixels in memory have a painter of their own.** `raster.Painter` fills what a `Rasterizer` with a
  depth buffer does, bit for bit, but knows no `Target`: one loop tests, shades and stores. It needs
  what a microcontroller's display does not give, 32-bit pixels in memory, and 4 B more for each 16 by 8
  of them (10 KB at 768×432, 29 KB at 1280×720). So the `Rasterizer` stays for all other targets, and a
  program links only what it uses. What makes it fast, by what recorded frames of zombies' village took
  in Go wasm (7,900 triangles, 74% of which show no pixel, 990,000 pixels tested and 350,000 passed):
  - Each block of 16 by 8 pixels keeps a depth that nothing in it is beyond, and that of a pixel known to
    be far. Most hidden triangles then cost a few comparisons: 1,700 of 7,000 get to their edges, and
    360,000 pixels are tested. With the single loop: 8.3 ms becomes 3.5.
  - Go's wasm goes through a jump table at every jump that is not to the next block. Edges are 64-bit
    fixed point with one addition per row, two attributes share a plane of 64 bits, and runs of 32 pixels
    or more go four at a time with a choice in place of a branch: 2.8 ms.
  - Triangles whose planes may leave the attribute range, those over 16,384 pixels across and slivers
    with a clamped gradient, are clamped where the ends of a row say so.
  - `Painter.Hides` answers the same question for what a program paints over the picture afterwards,
    such as smoke or marks on walls: whether what is painted stands before a box of pixels at a depth.
    It reads the blocks, looks at pixels only where a block does not say, and takes no memory. In
    zombies' worst play at 600 lines in Go wasm, where most of 327 marks are behind something, they went
    from 2.8 to 0.9 ms and strings of smoke from 1.4 to 0.5, with the same pixels.
  - `Painter.Behind` paints a `raster.Gradient`, such as a sky, last: on the pixels nothing was painted
    on, which the blocks tell without a look at most of the others. Its colours are given at the corners
    of cells of 16 by 8 pixels and change every four pixels across and two down, dithered in 4 by 4 of
    those as dark skies would show bands. About 9 instructions a pixel, and a comparison for a block that
    is full. A dome of triangles for zombies' sky took a quarter more of a frame than none, as it was painted
    under everything or tested against it; this takes 1%.
  - A smooth triangle whose three corners have one colour is painted as a flat one, with the same
    pixels. Under zombies' open sky, where 73% of the smooth triangles are so, that takes 5% off the
    usual frame and 10% off the worst in Go wasm. `Rasterizer.Smooth` does the same: in its benchmarks,
    with every smooth triangle of one colour, it runs 36% fewer instructions for large triangles and 19%
    fewer for a busy view on 386, whose 64-bit arithmetic is closest to a microcontroller's, and 19% and
    10% fewer in Go wasm. Where corners differ, the two comparisons it costs do not show in the counts,
    and its code grows by 444 B on 32-bit ARM.

  | Paint of recorded frames, `Rasterizer` → `Painter`, ms | 432 lines | 600 lines | 720 lines |
  |---|---|---|---|
  | Village, Go wasm | 7.9 → 2.7 | 12.0 → 4.1 | 15.5 → 5.2 |
  | Building, Go wasm | 7.8 → 3.7 | 12.6 → 5.4 | 16.5 → 6.9 |
  | Village, native, one thread | 3.1 → 1.5 | | 6.3 → 3.2 |
  | Building, native, one thread | 3.2 → 2.0 | | 6.8 → 4.4 |

  Measured and not kept: pointers without bounds checks in the pixel loops (no change), four at a time
  for runs from 8 pixels on (slower), blocks looked at also for triangles up to 32 by 16 pixels (slower),
  and the exact farthest depth of a block, worked out again when something was painted there (a quarter
  of the time for paint; now the first far pixel ends the search). *Revisit when* Go's wasm gets SIMD,
  `Bins` is to paint tiles with it, for which it needs a stride, or a microcontroller game's frame shows
  many hidden triangles. The `Rasterizer` would then get coarse depth of its own: the farthest depth of
  each 16 pixels of a row, 2 B each in the caller's buffer (41 KB at 768×432), so that spans behind
  everything drawn are skipped. It was tried in Go wasm before the `Painter`: zombies' village went from
  8.9 to 7.8 ms a frame at 432 lines, and a busy view where little is hidden ran 6–8% slower.
- **The vertex stage has a short way for vertices in view.** Most are, and of them nothing can leave its
  range, so they are projected at once, with no clamps. Go's wasm calls its runtime for every `min` and
  `max` of floats, so the others use comparisons. The triangles are the same, bit for bit. In wasm the
  village takes 1.0 ms instead of 3.2 and 1.5 instead of 5.2 in its worst frame. Not kept: quads that say
  which axis they face, so that those facing away are not transformed (3 to 5% of a frame), and to test
  the box of a whole mesh against what is painted (12% of the vertices are in hidden ones).
- **Games ship Go's wasm; TinyGo's is measured.** Zombies' web client builds with TinyGo 0.46
  (`-target=wasm -opt=2 -no-debug`) without a changed line: 3.3 MB against 8.7 (1.3 against 2.5
  gzipped). It joined a server and played, and its log replays clean. With the faster rasterizer
  a frame takes 10.4–12.1 ms against 16.5–18.4 at 432 lines and 19.5–20.5 against 30.2–32.2 at
  720 lines; the vertex stage 1.5 ms against 3.4. Its slowest twentieth of frames at 720 lines
  spreads over 34–47 ms against 36–40, cause unknown, perhaps its collector. Not tried: sound,
  WebGPU, long games, Firefox, Safari. *Revisit when* a game wants the frame time, after a look
  at those slow frames.
- **The `bindings` module replaces the engine with `../`.** The repository is not published, so
  `bindings/go.mod` requires the engine at the zero pseudo-version and replaces it with the parent
  directory. *Revisit when* the engine is published: require a real version and drop the replace.
- **Go mixer: linear interpolation in blocks of 64 frames.** Q14 gains up to 4, 16.16 steps, 4 extra
  bits in the sum, so 256 voices fit 32 bits. Levels above 75% of full scale are bent by the limiter.
  - *Cost.* About 3 ns per voice and frame on an i5-12400F shared with a desktop session (2.6–3.2
    mono, 3.3–5.1 stereo, 2.7–4.8 mono from a source without a view): 48 voices at 48 kHz take
    0.7% of a core. The sound example's mixer with 12 voices is 2520 bytes. On the pico, a program
    that plays 8 voices has 8.2 KB more flash than one that does not, and a `Player` is 960 bytes
    of RAM besides what `Config.Size` says. It is built, not yet run on hardware, so its speed is
    unknown.
  - *Every source goes through one path*: a block's frames are read, then mixed. A source with a
    view skips the copy.

  - *Loading while playing* uses a ring of 4 loads beside the commands: 256 B on 64-bit targets, 176 B
    on 32-bit ones, and two atomic loads per read of the output. A fifth load before the output
    reads gets `ErrBusy`. Voices of a replaced sound are cut, not faded: fading them would take a
    copy of the slot per voice, 56 B.

  *Revisit when* high rates alias audibly, or mixing shows in a microcontroller's profile.
- **A bus can be dulled, not only quieted.** `List.SetLowPass(bus, hz)` cuts what lies above hz by
  12 dB an octave, gliding there over `FadeMs` in equal steps of pitch; 0 ends it. Hearing lost to
  a blast, or heard through a wall, loses the high notes first, which a gain cannot do. Recoil has
  one low-pass for every sound (`snd_filter`, through OpenAL's EFX:
  `Recoil: rts/System/Sound/OpenAL/Sound.cpp`); here each bus has its own, so the ringing of the
  ears plays clear on a bus of its own.
  - *The Go mixer* sums a dull bus's voices apart and runs them through a state-variable filter in
    the trapezoidal form of Zavalishin and Simper, which stays steady while its cutoff moves. Its
    coefficients come from a table of semitones made at `Configure`, and move a little every frame
    while the cutoff glides, so the mixer still uses no floats per sample. Each integrator carries
    the part of a step below a unit to the next, or at low cutoffs it never settles: a sound that
    ends leaves silence to the bit. Turning a filter on or off fades over a block. Levels are
    within 0.01 dB of a Butterworth filter's.
  - *Cost.* The Mixer is 1.9 KB larger (filters 896 B, table 488 B, a block of the bus 512 B), a
    command 4 B larger, and a `mix.Player`'s queue at least 16 commands, as starting sends every
    bus's gain and cutoff. With no dull bus, mixing costs one comparison per 64 frames: within
    0.02% of the instructions it took before. A dull bus costs about 140 instructions a frame
    natively and 260 in Go's wasm, whatever its number of voices: some 0.15% of a core at 48 kHz.
  - *soundweb* puts a `BiquadFilterNode` between the bus and the compressor only while it has a
    cutoff. Going back to none, the cutoff rises to half the rate, where the filter changes
    nothing, and only then is the node taken out, so it does not click.

  *Revisit when* a game wants sounds dulled one by one, as a wall between the listener and each
  source does: a cutoff per voice costs per voice, not per bus.
- **There is one room, and each voice says how much of it it wakes.** `List.SetRoom(bus, decay, onset, cutoff, fade)` says what the listener
  stands in: how long it rings, twice as fast at the cutoff, and how late its first answer is. `Params.Room` is how loud it answers a
  voice: 1 brings back as much energy as the sound has, whatever the decay, so a game reckons with energies and never tunes the room
  by ear. It does not hang on the voice's own gain, bus or side, as what comes back of a far sound is as loud as that of a near one.
  Recoil has the same shape through OpenAL's EFX, one reverb for all sources with a send of each, by the two dozen parameters of an EAX preset
  (`Recoil: rts/System/Sound/OpenAL/EFX.h`). What a room is and how loud it answers is the game's to know.
  - *The Go mixer* (`audio/mix/room.go`) is a feedback delay network after Jot and Chaigne (1991), as J. O. Smith's
    [Physical Audio Signal Processing](https://ccrma.stanford.edu/~jos/pasp/) has it: four allpass filters, then eight delay lines of 10 to
    38 ms that feed each other through a Hadamard matrix, each with a gain and a one-pole filter for the decay. All of it is integers, and
    the gain that makes the energy 1 follows from the gains of the lines. Measured at 0.2 to 3 s: energy within 0.1 dB, decay within 2% from
    0.4 s on, sides within 1.2 dB, as dense as noise after 60 ms. A Householder matrix, one addition cheaper, was tried first and rang like a pipe:
    with eight lines it hands on most of each line to itself.
  - *soundweb* cannot build that of `DelayNode`s. Chrome gives what goes in a circle a block of 128 frames too late or not, in no order that it
    promises, and the circle then grows louder without end; an `AudioWorklet` needs https, which a game on a local network has not. So
    `mix.Echo` makes what the same network answers to an impulse, a millisecond of work per `Poll`, and a `ConvolverNode` does the rest. It keeps the last
    six rooms, and while one is made the nearest of those is heard. Both players are within 0.01 dB of each other.
  - *Memory.* Only with `mix.Config.Room`: 53 KB at 44.1 kHz, of which the lines and filters are 37 KB, as sound has to wait there 207 ms in all, and
    the ring that the onset is taken from 16 KB. The Mixer is 3.4 KB larger with or without, for a block of what goes in and of what comes
    out, and a command 8 bytes. Browsers hold 0.9 MB for each second and room.
  - *Cost.* The room takes 445 instructions a frame and a voice that it answers 8 more, natively: 16 voices all answered take 1440 against 873.
    Configured and silent it is 24. In Chrome the convolver takes 0.5% of a core at 0.3 s, 0.9% at 0.8 and 2% at 1.8, off the page's thread; to
    make a room takes 4 polls for half a second of it and 8 for 1.35, at 0.7 ms each, the first time that it is entered.

  *Revisit when* a game wants to hear two rooms at once, as through a door, or a microcontroller wants a room: at a quarter of the rate it is 13 KB.
- **oto is an output, not the interface.** One oto player reads the mixer. oto's own interface
  has one `io.Reader` per sound, and its mixer uses maps, goroutines and condition variables. On
  Linux with PulseAudio the adapter allocates about 2 small objects per read, 188 a second (3 KB),
  all inside oto and its driver. oto has one context per process, so `Stop` suspends it. *Revisit
  when* that garbage shows, or the two 30 ms buffers are heard as delay.
- **Songs need not be stored.** `audio/synth` has the parts that vibrate, and `synth.Voice` is all that a `synth.Song`
  knows of who plays, so a game brings voices of its own. `audio/synth/instrument` builds instruments from the parts: each has
  methods for what hands do to a real one (`Guitar.Pluck`, `Keys.Press`, `Drum.Hit`, `Guiro.Scrape`), and `Play` reads a note and
  calls them. Whether a song is played live or into memory is up to who holds it, not to its instruments or notes: it is an
  `audio.Source` without a view, and `Song.Read` gives the same samples to who wants to keep or treat them. The first one, 44 s of three guitars, a drum and wind at 22 kHz, against the same made in advance:

  | | Made in advance | Played |
  |---|---|---|
  | Before it can play | 0.25 s | 0.3 ms |
  | Memory | 4 MB | 150 KB |
  | While it plays, i5-12400F | A copy | 0.3% of a core |

  A string costs about 8 ns a sample there, and a key with two waves 12. `soundweb` copies whole sounds, so in browsers it costs 0.4 s over the first 15 polls
  and 8 MB all the same. Samples are floats: a processor without an FPU needs clips. *Revisit when* one of those shows.
- **No runtime call per sample.** `audio.WritePCM(dst, samples)` replaced `AppendPCM`, which grew a slice and clamped with
  `min` and `max` for each sample, and `Keys` and `Drum` compare where they called `min`: of floats, Go's wasm calls its runtime
  for it. The samples are the same, bit for bit, and it takes no memory. User-space cycles per sample, medians on an i5-12400F:

  | Before → after | Go wasm | Native |
  |---|---|---|
  | Floats to 16-bit PCM | 86 → 13 | 6.7 → 0.6 |
  | `Keys`, one key | 99 → 56 | 26 → 24 |
  | `Drum`, one blow | 101 → 54 | 28 → 27 |
- **The browser mixes by default.** `soundweb` keeps mixing off the page's one thread, so a slow
  frame is not heard. It costs a second implementation of the voice rules (490 lines), a float copy
  of every sound, streams included, and about ten JavaScript calls per sound started. The Go mixer runs
  there through `soundoto`, with 80 ms buffers. *Revisit when* the players' differences bother.
- **No I2S output yet.** `audio.Frame` is the word `machine.I2S.WriteStereo` takes on ESP32.
  Two things are missing: that call blocks and cannot say how much room is left, and
  `piolib.I2S` on the RP2040 feeds its FIFO without DMA, so sound would break up while a frame
  renders. *Revisit when* a microcontroller game wants sound.
- **Script coroutines on microcontrollers.** The compiled-Go coroutine runtime (section 13.3)
  relies on `iter.Pull`, not yet verified under TinyGo. *Revisit* before a microcontroller game
  uses coroutine scripts.
- **Profile rings are rows of `uint32`.** A cell per probe per frame: 128 frames of 24 probes take
  12 KiB, 16 of 16 on a microcontroller 1 KiB. A cell holds 4.3 s of nanoseconds and saturates past
  it. `Start` and `Stop` read the clock twice: 172 cycles with the default clock (`time.Since`) on
  the i5-12400F, no allocation. In wasm `performance.now` resolves 5 to 100 µs, enough for stages
  of milliseconds; microsecond work is counted or measured in cycles. A summary sorts a copy into
  the caller's scratch for the median, where Recoil keeps a percentage over 500 ms windows and a
  peak it halves every 6 s. Zombies (v203) times its stages with it, shows median and worst in its
  overlay, and splits its automatic resolution's cost into fixed and per-pixel time measured on the
  player's machine; it needed `Reset` with its own array, `Add`, `Summarize` and `AppendText`, and
  costs 15 µs a frame in wasm and 3.3 µs natively with 12 bands, with no allocation. In 240
  simulated machines the measured split changed the picked size in 142, settling in one step
  instead of up to six. Its numbers also showed a limit of timing on a desktop set to save power:
  when cheap frames leave the processor idle, its clock slows. Paced at 60 Hz, its vertex stage
  took 6 to 16 ms at 216 lines against 3 to 5 at 720; paced as on a 144 Hz screen it held at
  3.3 ms at 216 lines, and fixed plus per-pixel time held. Since v204 it aims at 40 frames a
  second, a whole number of refreshes, and judges the median frame from the ring: judged by a
  smoothed mean, the picked size chased the clock between 216 and 900 lines. The clock is the
  game's to handle, as a browser has no cycle counter. *Revisit when* the engine runs
  a stage on workers that needs a time per worker (Recoil's thread barcode), or a game wants a
  profiler such as Tracy.
- **Levels of detail are chosen by pixels covered.** One float division per instance, and the
  levels follow the resolution: zombies' "Automatic" picks between 216 and 1080 lines, and at 216
  a far mesh comes five times as near. Four mesh levels at most, 20 bytes a def. `Size` and `LOD`
  are built; icons (`Sprites`, `Atlas`, `Mask`) are not, as no game needs them. Choosing one of two
  meshes from the view depth costs, per instance, against the squared-distance cutoff zombies uses
  for its far sandbags: 9.3 cycles and 45 instructions against 5.4 and 14 on the i5-12400F, 63 and
  243 against 27 and 62 in Go's wasm, 16 and 56 against 5 and 11 under TinyGo; at ten thousand
  instances, 0.4 Mcycles a frame in wasm. Go's `max` on floats costs 9 instructions for NaN and
  −0, so `Pixels` compares instead (4 instructions and 1.5 cycles fewer); comparing levels as
  integers saved nothing. No hysteresis: an instance at a level's edge may switch back and forth
  as the camera moves. *Revisit when* a game needs icons that keep their size in the world, as
  Recoil's default does, more than four levels, or hysteresis against popping.
- **Assets: one pack format, views when addressable, sim kinds in the content hash.** Not built
  yet: zombies makes its meshes and sounds in code and embeds its maps as text. Designed to cost
  48 bytes for a `Pack`, a binary search per name at load, and one validation pass per decoded
  asset. *Revisit when* a game ships files, or needs compression, or a modding layer (Recoil's
  VFS sections and dependencies).
- **Scripts are generic over the game's context.** The engine has no world type and no event type,
  so `script.Script[C]` takes whatever the game hands it, as tlsauto knows no payload. An
  `Instance` is 20 bytes in the state. Not built yet: zombies' rules are `switch`es over its own
  arrays, and its bots make controls, as players do, so they are not scripts. *Revisit when* a game
  wants rules written apart from its sim, or an interpreting runtime for hot reload.
