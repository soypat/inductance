package presentgl

import (
	"fmt"
	"image/color"
	"os"
	"runtime"
	"testing"

	"github.com/go-gl/gl/v3.3-core/gl"
	"github.com/go-gl/glfw/v3.4/glfw"
	"github.com/soypat/inductance/render/raster"
)

// GL calls run on the main OS thread, as GLFW requires, through onMain.

func init() { runtime.LockOSThread() }

var mainQueue = make(chan func())

func TestMain(m *testing.M) {
	done := make(chan int)
	go func() { done <- m.Run() }()
	for {
		select {
		case f := <-mainQueue:
			f()
		case code := <-done:
			if glWin != nil {
				glWin.Destroy()
				glfw.Terminate()
			}
			os.Exit(code)
		}
	}
}

// onMain runs f on the main thread. f must not call t.Fatal or t.Skip.
func onMain(f func()) {
	done := make(chan struct{})
	mainQueue <- func() { defer close(done); f() }
	<-done
}

var (
	glWin *glfw.Window
	glErr error
)

// glSetup creates a hidden window with a GL 3.3 core context, or skips the test without a
// display.
func glSetup(t *testing.T) {
	t.Helper()
	onMain(func() {
		if glWin != nil || glErr != nil {
			return
		}
		if glErr = glfw.Init(); glErr != nil {
			return
		}
		glfw.WindowHint(glfw.Visible, glfw.False)
		glfw.WindowHint(glfw.ContextVersionMajor, 3)
		glfw.WindowHint(glfw.ContextVersionMinor, 3)
		glfw.WindowHint(glfw.OpenGLProfile, glfw.OpenGLCoreProfile)
		glfw.WindowHint(glfw.OpenGLForwardCompatible, glfw.True)
		if glWin, glErr = glfw.CreateWindow(16, 16, "presentgl test", nil, nil); glErr != nil {
			glfw.Terminate()
			return
		}
		glWin.MakeContextCurrent()
		glErr = gl.Init()
	})
	if glErr != nil {
		t.Skip("no GL context:", glErr)
	}
}

// TestPresent shows a 4 by 2 image of distinct pixels on framebuffers of its size and larger,
// and reads them back: the image's top row must be at the top and each framebuffer pixel must
// hold the image pixel it lies over.
func TestPresent(t *testing.T) {
	glSetup(t)
	img := raster.NewImage(4, 2)
	at := func(x, y int) color.NRGBA {
		return color.NRGBA{uint8(10 + 40*x), uint8(200 - 90*y), uint8(7 * (x + 1) * (y + 1)), 255}
	}
	for y := range 2 {
		for x := range 4 {
			img.Pixels(y, x, []byte{at(x, y).R, at(x, y).G, at(x, y).B, 255})
		}
	}
	tests := []struct{ fbw, fbh int }{
		{4, 2},
		{12, 6}, // Each image pixel covers 3 by 3.
	}
	for _, tt := range tests {
		var got []byte
		var err error
		onMain(func() { got, err = present(&img, tt.fbw, tt.fbh) })
		if err != nil {
			t.Fatal(err)
		}
		for y := range tt.fbh { // Rows read back bottom first.
			for x := range tt.fbw {
				i := 4 * ((tt.fbh-1-y)*tt.fbw + x)
				g := color.NRGBA{got[i], got[i+1], got[i+2], got[i+3]}
				if w := at(x*4/tt.fbw, y*2/tt.fbh); g != w {
					t.Fatalf("%d×%d: pixel (%d, %d) from the top is %v, want %v", tt.fbw, tt.fbh, x, y, g, w)
				}
			}
		}
	}
}

// present shows img on a fbw by fbh framebuffer of its own and returns its pixels as
// glReadPixels gives them, bottom row first.
func present(img *raster.Image, fbw, fbh int) ([]byte, error) {
	var tex, fbo uint32
	gl.GenTextures(1, &tex)
	defer gl.DeleteTextures(1, &tex)
	gl.BindTexture(gl.TEXTURE_2D, tex)
	gl.TexImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, int32(fbw), int32(fbh), 0, gl.RGBA, gl.UNSIGNED_BYTE, nil)
	gl.GenFramebuffers(1, &fbo)
	defer gl.DeleteFramebuffers(1, &fbo)
	gl.BindFramebuffer(gl.FRAMEBUFFER, fbo)
	gl.FramebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, tex, 0)
	if s := gl.CheckFramebufferStatus(gl.FRAMEBUFFER); s != gl.FRAMEBUFFER_COMPLETE {
		return nil, fmt.Errorf("framebuffer status %#x", s)
	}
	var s Screen
	if err := s.Configure(); err != nil {
		return nil, err
	}
	defer s.Close()
	s.Present(img, fbw, fbh)
	gl.BindFramebuffer(gl.READ_FRAMEBUFFER, fbo)
	pix := make([]byte, 4*fbw*fbh)
	gl.PixelStorei(gl.PACK_ALIGNMENT, 1)
	gl.ReadPixels(0, 0, int32(fbw), int32(fbh), gl.RGBA, gl.UNSIGNED_BYTE, gl.Ptr(pix))
	gl.BindFramebuffer(gl.FRAMEBUFFER, 0)
	if e := gl.GetError(); e != gl.NO_ERROR {
		return nil, fmt.Errorf("GL error %#x", e)
	}
	return pix, nil
}
