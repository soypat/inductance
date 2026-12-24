// Package presentgl shows the software backend's frames in an OpenGL 3.3 window, such as one
// GLFW opens: each frame is uploaded to a texture and blitted to the window's framebuffer,
// scaled to its size. No shader is involved.
package presentgl

import (
	"errors"
	"unsafe"

	"github.com/go-gl/gl/v3.3-core/gl"
	"github.com/soypat/inductance/render/raster"
)

// Screen shows raster images in the current OpenGL context. Use it from the goroutine, and OS
// thread, that owns the context.
type Screen struct {
	tex, fbo uint32
	w, h     int // Size of the texture.
}

// Configure loads the OpenGL functions of the current context and creates the texture and
// framebuffer that frames pass through.
func (s *Screen) Configure() error {
	if err := gl.Init(); err != nil {
		return err
	}
	s.Close()
	gl.GenTextures(1, &s.tex)
	gl.GenFramebuffers(1, &s.fbo)
	if s.tex == 0 || s.fbo == 0 {
		return errors.New("presentgl: creating texture or framebuffer failed")
	}
	return nil
}

// Present uploads img and blits it to the framebuffer bound for drawing, the window's unless
// the caller bound another, filling fbWidth by fbHeight pixels with the nearest image pixel.
// The texture is created again only when the image size changes. The caller swaps buffers.
func (s *Screen) Present(img *raster.Image, fbWidth, fbHeight int) {
	if img.W <= 0 || img.H <= 0 {
		return
	}
	gl.BindTexture(gl.TEXTURE_2D, s.tex)
	gl.BindFramebuffer(gl.READ_FRAMEBUFFER, s.fbo)
	if img.W != s.w || img.H != s.h {
		s.w, s.h = img.W, img.H
		gl.TexImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, int32(s.w), int32(s.h), 0, gl.RGBA, gl.UNSIGNED_BYTE, nil)
		gl.TexParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST)
		gl.TexParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST)
		gl.FramebufferTexture2D(gl.READ_FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, s.tex, 0)
	}
	gl.PixelStorei(gl.UNPACK_ALIGNMENT, 4)
	gl.PixelStorei(gl.UNPACK_ROW_LENGTH, int32(img.Stride/4))
	gl.TexSubImage2D(gl.TEXTURE_2D, 0, 0, 0, int32(img.W), int32(img.H), gl.RGBA, gl.UNSIGNED_BYTE, unsafe.Pointer(&img.Pix[0]))
	gl.PixelStorei(gl.UNPACK_ROW_LENGTH, 0)
	// The image's first row is its top; GL's is the bottom. Blitting to a destination
	// rectangle that runs from top to bottom flips it.
	gl.BlitFramebuffer(0, 0, int32(img.W), int32(img.H), 0, int32(fbHeight), int32(fbWidth), 0, gl.COLOR_BUFFER_BIT, gl.NEAREST)
	gl.BindFramebuffer(gl.READ_FRAMEBUFFER, 0)
}

// Close deletes the screen's GL objects. Configure makes it usable again.
func (s *Screen) Close() {
	if s.fbo != 0 {
		gl.DeleteFramebuffers(1, &s.fbo)
	}
	if s.tex != 0 {
		gl.DeleteTextures(1, &s.tex)
	}
	*s = Screen{}
}
