//go:build js

// Command web plays the sound demo in a browser. The browser mixes, or the Go mixer if the
// page's address ends in ?mixer=go. Browsers only start sound after a click or a key.
//
// Build and serve, from this directory:
//
//	GOOS=js GOARCH=wasm go build -o main.wasm .
//	cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" .
//	python3 -m http.server 8000
//
// then open http://localhost:8000. Stats print to the browser console.
package main

import (
	"fmt"
	"strings"
	"syscall/js"
	"time"

	"github.com/soypat/inductance/audio"
	"github.com/soypat/inductance/audio/mix"
	"github.com/soypat/inductance/bindings/examples/sound/internal/demo"
	"github.com/soypat/inductance/bindings/sound/soundoto"
	"github.com/soypat/inductance/bindings/sound/soundweb"
)

func main() {
	var player audio.Player
	if strings.Contains(js.Global().Get("location").Get("search").String(), "mixer=go") {
		p := new(mix.Player)
		check(p.Configure(new(soundoto.Output), mix.DefaultConfig(demo.Rate, demo.Voices, int(demo.NumSounds))))
		player = p
	} else {
		p := new(soundweb.Player)
		check(p.Configure(soundweb.Config{Voices: demo.Voices, Sounds: int(demo.NumSounds)}))
		player = p
	}
	var d demo.Demo
	check(d.Configure(player))

	start := time.Now()
	report := start
	var was audio.State
	var frame js.Func
	frame = js.FuncOf(func(js.Value, []js.Value) any {
		state, err := d.Step(time.Since(start).Seconds())
		if err != nil {
			fmt.Println(err) // Stop: no next frame is requested.
			return nil
		}
		if state != was {
			fmt.Println("output is", state)
			js.Global().Get("document").Call("getElementById", "state").Set("textContent", state.String())
			was = state
		}
		if now := time.Now(); now.Sub(report) >= time.Second {
			fmt.Printf("%+v, %d commands dropped\n", player.Stats(), d.Dropped())
			report = now
		}
		js.Global().Call("requestAnimationFrame", frame)
		return nil
	})
	js.Global().Call("requestAnimationFrame", frame)
	select {}
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
