<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./logo-dark.png">
    <img src="./logo.png" alt="Inductance" width="280">
  </picture>
</h1>

Inductance, a game engine lovingly inspired by the [Recoil](https://github.com/beyond-all-reason/RecoilEngine) engine.

Run games on desktop, web browser,  microcontrollers, cellphones and pretty much anywhere.

See [DESIGN](./DESIGN.md) for information on how we've designed this project.

## Packages
The engine module depends on nothing but [`kui`](https://github.com/soypat/kui), [`geometry`](https://github.com/soypat/geometry) and [`intrusive`](https://github.com/soypat/intrusive). Everything that touches a window, a GPU or a speaker lives in the separate [`bindings`](./bindings) module.

- `inductance`: Vocabulary the engine's packages share: the error enum and the commands given to the sim.
- [`inductance/fix`](./fix): Fixed-point numbers of the deterministic simulation. Integers only, so results are bit-identical on every architecture, under gc and TinyGo, and across the peers of a lockstep game.
- [`inductance/rng`](./rng): PCG32 random numbers. A generator is a plain value of two words that lives inside sim state, so every peer draws the same numbers.
- [`inductance/arena`](./arena): What a sim's systems keep about the things in its arenas: dense lists of handles to sweep and the graveyard that defers deletion to the next tick.
- [`inductance/grid`](./grid): Answers the questions a game asks of a tile map: whether a body fits, where it slides along walls, how far a ray goes, whether one point sees another, and which way leads around the walls to a goal. Fixed point, allocates nothing at run time.
- [`inductance/lockstep`](./lockstep): Keeps the peers of a deterministic simulation in step: state as words and bytes, checksums, the input of a tick, the log that records a game, the pacer of the ticks and the network's rings.
    - [`inductance/lockstep/audit`](./lockstep/audit): Reads sim state by its type: whether a type is plain enough to be state, what changed between two states, and the replay of a logged game. Uses reflection and allocates: for tests, servers and offline tools.
    - [`inductance/lockstep/locksteptest`](./lockstep/locksteptest): Checks that a sim is deterministic by running it twice side by side.
- [`inductance/physics`](./physics): Units of measure and the laws that go from one to another: energy, momentum, drag, collisions, how things turn, the size of explosions, and what a material withstands. Knows nothing of guns, bodies or games.
    - [`inductance/physics/ballistic`](./physics/ballistic): What flies out of a gun, a tube or an explosion: rounds from their data sheets, how they fly, the splinters they leave and what armour and flesh do to them.
    - [`inductance/physics/materialconst`](./physics/materialconst): What is known of real materials: data sheets of solids, densities of the media things fly through and the speed of sound in them.
- [`inductance/render`](./render): Backend-neutral vocabulary of drawing: where models are and what the camera sees. Software and WebGPU backends consume the same values.
    - [`inductance/render/rendersoft`](./render/rendersoft): Vertex stage of the software backend. Culls, transforms, clips and projects meshes into screen triangles.
    - [`inductance/render/raster`](./render/raster): Fills triangles for the software backend with exact integer coverage. Painting a screen in bands gives the same pixels as painting it at once, so a microcontroller can paint into a buffer of a few rows.
- [`inductance/audio`](./audio): Backend-neutral vocabulary of sound. A game's view collects a frame's commands in a list and submits them to a player.
    - [`inductance/audio/mix`](./audio/mix): The engine's own mixer. Adds up voices on one thread in integers only, so it suits processors without floating point.
    - [`inductance/audio/synth`](./audio/synth): Makes sound out of nothing but numbers: strings, rings, waves, noise, filters and effects, the voices that play notes on them and the songs written for several voices.
    - [`inductance/audio/synth/instrument`](./audio/synth/instrument): Instruments that play notes, with methods for what hands do to a real one, such as `Guitar.Pluck`.
- [`inductance/ui`](./ui): Joins [`kui`](https://github.com/soypat/kui) to the engine. Splits a frame's input between the UI and the world and turns the world's share into commands.
    - [`inductance/ui/uisoft`](./ui/uisoft): Shows `kui` draw lists on the software backend's screen, painted on the CPU.
- [`inductance/par`](./par): Fork-join parallel loops on a fixed set of goroutines. Hands out work without spawning or allocating.
- [`inductance/profile`](./profile): Measures where a frame's time goes. Keeps the last frames' probes so an overlay, a resolution picker or a benchmark reads the median and the worst of each.
- [`inductance/internal`](./internal): Counting of processor cycles and instructions, for measurements that do not move with the clock speed.
- [`inductance/bindings`](./bindings): Separate module with the platform dependencies.
    - [`bindings/present/presentwgpu`](./bindings/present/presentwgpu): Shows the software backend's frames with WebGPU, natively and in the browser with the same code. First piece of the WebGPU backend.
    - [`bindings/present/presentgl`](./bindings/present/presentgl): Shows the software backend's frames in an OpenGL 3.3 window, such as one GLFW opens.
    - [`bindings/present/presentdom`](./bindings/present/presentdom): Shows the software backend's frames on an HTML canvas, for browsers without WebGPU.
    - [`bindings/sound/soundoto`](./bindings/sound/soundoto): Plays an `audio/mix` mixer on the speakers through [`oto`](https://github.com/ebitengine/oto), on Linux, macOS, Windows and browsers, without cgo.
    - [`bindings/sound/soundweb`](./bindings/sound/soundweb): Plays sounds with the browser's Web Audio API, which mixes on a thread of its own.
    - [`bindings/examples`](./bindings/examples): Turning cubes drawn by the software backend and a sound demo, each for desktop and web. Run from the bindings directory: `go run ./examples/cubes/glfw`.

This is a LLM assisted project.


