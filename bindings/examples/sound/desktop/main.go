// Command desktop plays the sound demo on the speakers, mixed by audio/mix.
//
// Run: go run ./examples/sound/desktop (from the bindings directory).
package main

import (
	"flag"
	"fmt"
	"log"
	"runtime"
	"time"

	"github.com/soypat/inductance/audio"
	"github.com/soypat/inductance/audio/mix"
	"github.com/soypat/inductance/bindings/examples/sound/internal/demo"
	"github.com/soypat/inductance/bindings/sound/soundoto"
)

func main() {
	length := flag.Duration("for", 30*time.Second, "how long to play")
	flag.Parse()

	cfg := mix.DefaultConfig(demo.Rate, demo.Voices, int(demo.NumSounds))
	fmt.Printf("mixer: %d bytes\n", cfg.Size())
	var out soundoto.Output
	var player mix.Player
	check(player.Configure(&out, cfg))
	var d demo.Demo
	check(d.Configure(&player))

	var was audio.State
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	report := start
	for time.Since(start) < *length {
		state, err := d.Step(time.Since(start).Seconds())
		check(err)
		if state != was {
			fmt.Println("output is", state)
			was = state
		}
		if now := time.Now(); now.Sub(report) >= time.Second {
			runtime.ReadMemStats(&after)
			fmt.Printf("%+v, %d commands dropped, %d allocations\n", player.Stats(), d.Dropped(), after.Mallocs-before.Mallocs)
			runtime.ReadMemStats(&before)
			report = now
		}
		time.Sleep(time.Second / 60)
	}
	check(player.Stop())
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
