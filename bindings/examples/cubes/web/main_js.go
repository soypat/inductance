//go:build js

// Command web shows the cubes demo on an HTML canvas: the software backend paints each frame on
// the page's one thread, and presentdom puts it on the canvas.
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
	"syscall/js"
	"time"

	"github.com/soypat/inductance/bindings/examples/cubes/internal/demo"
	"github.com/soypat/inductance/bindings/present/presentdom"
)

const width, height = 960, 540

func main() {
	var canvas presentdom.Canvas
	if err := canvas.Configure(js.Global().Get("document").Call("getElementById", "screen"), width, height); err != nil {
		panic(err)
	}
	var d demo.Demo
	if err := d.Configure(demo.Config{Width: width, Height: height, Workers: 1, Grid: 20}); err != nil {
		panic(err)
	}
	start := time.Now()
	report := start
	var frame js.Func
	frame = js.FuncOf(func(js.Value, []js.Value) any {
		if err := d.Step(int64(time.Since(start))); err != nil {
			fmt.Println(err) // Stop drawing: no next frame is requested.
			return nil
		}
		if err := canvas.Present(d.Image()); err != nil {
			panic(err)
		}
		if now := time.Now(); now.Sub(report) >= time.Second {
			if s := d.TakeStats(); s.Frames > 0 {
				n := time.Duration(s.Frames)
				fmt.Printf("%.0f fps, cull %v, vertex %v, paint %v per frame, %d triangles, %d ticks dropped\n",
					float64(s.Frames)/now.Sub(report).Seconds(), s.Cull/n, s.Vertex/n, s.Paint/n, s.Triangles/s.Frames, s.TicksDropped)
			}
			report = now
		}
		js.Global().Call("requestAnimationFrame", frame)
		return nil
	})
	js.Global().Call("requestAnimationFrame", frame)
	select {}
}
