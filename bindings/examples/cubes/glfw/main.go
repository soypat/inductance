// Command glfw shows the cubes demo in a GLFW window: the software backend paints each frame in
// tiles on every CPU, and presentgl blits it to the window.
//
// Run: go run ./examples/cubes/glfw (from the bindings directory).
package main

import (
	"fmt"
	"log"
	"runtime"
	"time"

	"github.com/go-gl/glfw/v3.4/glfw"
	"github.com/soypat/inductance/bindings/examples/cubes/internal/demo"
	"github.com/soypat/inductance/bindings/present/presentgl"
)

// GLFW and OpenGL must be used from the main OS thread.
func init() { runtime.LockOSThread() }

const width, height = 960, 540

func main() {
	check(glfw.Init())
	defer glfw.Terminate()
	glfw.WindowHint(glfw.ContextVersionMajor, 3)
	glfw.WindowHint(glfw.ContextVersionMinor, 3)
	glfw.WindowHint(glfw.OpenGLProfile, glfw.OpenGLCoreProfile)
	glfw.WindowHint(glfw.OpenGLForwardCompatible, glfw.True)
	win, err := glfw.CreateWindow(width, height, "inductance: cubes", nil, nil)
	check(err)
	defer win.Destroy()
	win.MakeContextCurrent()
	glfw.SwapInterval(1)

	var screen presentgl.Screen
	check(screen.Configure())
	defer screen.Close()
	var d demo.Demo
	check(d.Configure(demo.Config{Width: width, Height: height, Workers: runtime.NumCPU(), Grid: 20}))
	defer d.Close()

	start := time.Now()
	report := start
	for !win.ShouldClose() {
		glfw.PollEvents()
		if err := d.Step(int64(time.Since(start))); err != nil {
			log.Print(err)
			return
		}
		fbw, fbh := win.GetFramebufferSize()
		screen.Present(d.Image(), fbw, fbh)
		win.SwapBuffers()
		if now := time.Now(); now.Sub(report) >= time.Second {
			printStats(d.TakeStats(), now.Sub(report))
			report = now
		}
	}
}

func printStats(s demo.Stats, over time.Duration) {
	if s.Frames == 0 {
		return
	}
	n := time.Duration(s.Frames)
	fmt.Printf("%.0f fps, cull %v, vertex %v, paint %v per frame, %d triangles, %d dropped, %d ticks dropped\n",
		float64(s.Frames)/over.Seconds(), s.Cull/n, s.Vertex/n, s.Paint/n, s.Triangles/s.Frames, s.Dropped/s.Frames, s.TicksDropped)
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
