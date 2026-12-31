package presentwgpu

import (
	"errors"
	"math/rand/v2"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/oliverbestmann/webgpu/wgpu"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
	"github.com/soypat/inductance/render/rendersoft"
)

// The tests draw into offscreen textures of a headless device, read back. They are skipped
// without a WebGPU adapter, natively or in a browser. WGPU_FORCE_FALLBACK_ADAPTER=1 asks for a
// software adapter.

var (
	devOnce sync.Once
	dev     *wgpu.Device
	devErr  error
)

func device(t testing.TB) *wgpu.Device {
	t.Helper()
	devOnce.Do(func() {
		inst := wgpu.CreateInstance(nil)
		if inst == nil {
			devErr = errors.New("no WebGPU instance") // A browser without navigator.gpu, or node.
			return
		}
		adapter, err := inst.RequestAdapter(&wgpu.RequestAdapterOptions{
			ForceFallbackAdapter: os.Getenv("WGPU_FORCE_FALLBACK_ADAPTER") == "1",
		})
		if err != nil {
			devErr = err
			return
		}
		dev, devErr = adapter.RequestDevice(nil)
	})
	if devErr != nil {
		t.Skip("no WebGPU device:", devErr)
	}
	return dev
}

// The screen is 64 pixels wide: rows of 256 bytes, the alignment of texture to buffer copies.
const sw, sh = 64, 48

// target is a texture drawn to and the buffer it is read back through.
type target struct {
	tex  *wgpu.Texture
	view *wgpu.TextureView
	buf  *wgpu.Buffer
}

func newTarget(t *testing.T, format wgpu.TextureFormat) *target {
	t.Helper()
	d := device(t)
	tex, err := d.TryCreateTexture(&wgpu.TextureDescriptor{
		Usage:         wgpu.TextureUsageRenderAttachment | wgpu.TextureUsageCopySrc,
		Dimension:     wgpu.TextureDimension2D,
		Size:          wgpu.Extent3D{Width: sw, Height: sh, DepthOrArrayLayers: 1},
		Format:        format,
		MipLevelCount: 1,
		SampleCount:   1,
	})
	if err != nil {
		t.Fatal(err)
	}
	view, err := tex.TryCreateView(nil)
	if err != nil {
		t.Fatal(err)
	}
	buf, err := d.TryCreateBuffer(&wgpu.BufferDescriptor{Usage: wgpu.BufferUsageMapRead | wgpu.BufferUsageCopyDst, Size: sw * sh * 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		buf.Release()
		view.Release()
		tex.Release()
	})
	return &target{tex: tex, view: view, buf: buf}
}

// read returns what was drawn to tg, as an image.
func (tg *target) read(t *testing.T) raster.Image {
	t.Helper()
	d := device(t)
	enc := d.CreateCommandEncoder(nil)
	enc.CopyTextureToBuffer(
		&wgpu.TexelCopyTextureInfo{Texture: tg.tex, Aspect: wgpu.TextureAspectAll},
		&wgpu.TexelCopyBufferInfo{Buffer: tg.buf, Layout: wgpu.TexelCopyBufferLayout{BytesPerRow: sw * 4, RowsPerImage: sh}},
		&wgpu.Extent3D{Width: sw, Height: sh, DepthOrArrayLayers: 1},
	)
	cmds := enc.Finish(nil)
	q := d.GetQueue()
	q.Submit(cmds)
	cmds.Release()
	enc.Release()
	var status wgpu.MapAsyncStatus
	tg.buf.MapAsync(wgpu.MapModeRead, 0, sw*sh*4, func(s wgpu.MapAsyncStatus) { status = s })
	d.Poll(true, nil)
	if status != wgpu.MapAsyncStatusSuccess {
		t.Fatalf("mapping status %v", status)
	}
	img := raster.NewImage(sw, sh)
	copy(img.Pix, tg.buf.GetMappedRange(0, sw*sh*4))
	tg.buf.Unmap()
	return img
}

// newScreen returns a screen of the screen's size drawing to a new target.
func newScreen(t *testing.T, format wgpu.TextureFormat, aa raster.AntialiasConfig) (*Screen, *target) {
	t.Helper()
	tg := newTarget(t, format)
	s := new(Screen)
	if err := s.Configure(Config{Device: device(t), Format: format, Antialias: aa}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Resize(sw, sh); err != nil {
		t.Fatal(err)
	}
	s.Target(tg.view)
	return s, tg
}

// pattern returns a w×h opaque image whose pixel (x, y) is c(x, y).
func pattern(w, h int, c func(x, y int) [3]uint8) raster.Image {
	img := raster.NewImage(w, h)
	for y := range h {
		for x := range w {
			v := c(x, y)
			copy(img.Pix[y*img.Stride+4*x:], []uint8{v[0], v[1], v[2], 255})
		}
	}
	return img
}

func gray(v uint8) [3]uint8 { return [3]uint8{v, v, v} }

func b2u(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

// differ returns the first pixel of got further than tol from want in a channel.
func differ(got, want *raster.Image, tol int) (x, y int, g, w []uint8, ok bool) {
	for y := range want.H {
		for x := range want.W {
			g, w := got.Pix[y*got.Stride+4*x:][:4], want.Pix[y*want.Stride+4*x:][:4]
			for c := range 4 {
				if d := int(g[c]) - int(w[c]); d > tol || -d > tol {
					return x, y, g, w, true
				}
			}
		}
	}
	return 0, 0, nil, nil, false
}

// TestAntialiasMatchesRaster holds the FXAA pass to raster.Antialias, pixel for pixel.
func TestAntialiasMatchesRaster(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	noise := pattern(sw, sh, func(x, y int) [3]uint8 {
		return [3]uint8{uint8(rng.IntN(256)), uint8(rng.IntN(256)), uint8(rng.IntN(256))}
	})
	for _, tc := range []struct {
		name  string
		world raster.Image
		aa    raster.AntialiasConfig
	}{
		{"stairs", pattern(sw, sh, func(x, y int) [3]uint8 { return gray(255 * b2u(y >= 10+x/7)) }), raster.AntialiasConfig{}},
		{"steep stairs", pattern(sw, sh, func(x, y int) [3]uint8 { return gray(255 * b2u(x >= 20+y/5)) }), raster.AntialiasConfig{}},
		{"thin line", pattern(sw, sh, func(x, y int) [3]uint8 { return gray(200 * b2u(y == 20)) }), raster.AntialiasConfig{}},
		{"disc", pattern(sw, sh, func(x, y int) [3]uint8 {
			in := (x-30)*(x-30)+(y-22)*(y-22) < 300
			return [3]uint8{40 + 180*b2u(in), 90, 200 - 150*b2u(in)}
		}), raster.AntialiasConfig{}},
		{"noise", noise, raster.AntialiasConfig{}},
		{"noise, short reach, high contrast", noise, raster.AntialiasConfig{Contrast: 90, Reach: 2}},
		{"stairs, long reach", pattern(sw, sh, func(x, y int) [3]uint8 { return gray(255 * b2u(y >= 10+x/20)) }), raster.AntialiasConfig{Reach: 30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, tg := newScreen(t, wgpu.TextureFormatRGBA8Unorm, tc.aa)
			if err := s.Present(&tc.world, render.Compose{Filter: render.FilterNearest, Antialias: render.AntialiasEdge}); err != nil {
				t.Fatal(err)
			}
			got := tg.read(t)
			want := raster.NewImage(sw, sh)
			var a raster.Antialias
			if err := a.Allocate(sw, sh, tc.aa); err != nil {
				t.Fatal(err)
			}
			a.Apply(&want, &tc.world)
			if x, y, g, w, ok := differ(&got, &want, 0); ok {
				t.Errorf("pixel (%d, %d) is %v, raster.Antialias gives %v", x, y, g, w)
			}
			if x, y, _, _, ok := differ(&want, &tc.world, 0); !ok && tc.name != "noise, short reach, high contrast" {
				t.Errorf("raster.Antialias changed nothing (%d, %d)", x, y)
			}
		})
	}
}

// newReference returns a rendersoft.Memory of the screen's size: the engine's reference, which tests
// drive with the same calls as the Screen and compare frames with.
func newReference(t *testing.T) *rendersoft.Memory {
	t.Helper()
	m := new(rendersoft.Memory)
	if err := m.Allocate(sw, sh, 2*sw, 2*sh, raster.AntialiasConfig{}); err != nil {
		t.Fatal(err)
	}
	if err := m.Resize(sw, sh); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestScale(t *testing.T) {
	checker := func(w, h int) raster.Image {
		return pattern(w, h, func(x, y int) [3]uint8 {
			return [3]uint8{uint8(x * 255 / w), uint8(y * 255 / h), 255 * b2u((x+y)%2 == 0)}
		})
	}
	s, tg := newScreen(t, wgpu.TextureFormatRGBA8Unorm, raster.AntialiasConfig{})
	ref := newReference(t)
	for _, tc := range []struct {
		name   string
		w, h   int
		filter render.Filter
		tol    int // GPUs may round linear blends either way.
	}{
		{"nearest, same size", sw, sh, render.FilterNearest, 0},
		{"nearest, twice", sw / 2, sh / 2, render.FilterNearest, 0},
		{"nearest, four times", sw / 4, sh / 4, render.FilterNearest, 0},
		{"nearest, four thirds", 48, 36, render.FilterNearest, 0},
		{"nearest, larger than the screen", 3 * sw / 2, 3 * sh / 2, render.FilterNearest, 0},
		{"linear, same size", sw, sh, render.FilterLinear, 0},
		{"linear, twice", sw / 2, sh / 2, render.FilterLinear, 1},
		{"linear, four thirds", 48, 36, render.FilterLinear, 1},
		{"nearest again: the size changes back", sw / 4, sh / 4, render.FilterNearest, 0},
	} {
		world := checker(tc.w, tc.h)
		c := render.Compose{Filter: tc.filter}
		if err := s.Present(&world, c); err != nil {
			t.Fatal(err)
		}
		ref.Present(&world, c)
		got := tg.read(t)
		if x, y, g, w, ok := differ(&got, ref.Frame(), tc.tol); ok {
			t.Errorf("%s: pixel (%d, %d) is %v, rendersoft.Memory gives %v", tc.name, x, y, g, w)
		}
	}
}

func TestOverlay(t *testing.T) {
	world := pattern(sw, sh, func(x, y int) [3]uint8 { return [3]uint8{200, 100, 50} })
	over := func(a uint8, r uint8) raster.Image {
		img := raster.NewImage(sw, sh)
		for y := range sh {
			for x := range sw {
				// Columns by thirds: alpha 0, a, and 255.
				alpha := [3]uint8{0, a, 255}[x*3/sw]
				copy(img.Pix[y*img.Stride+4*x:], []uint8{r, 0, 255, alpha})
			}
		}
		return img
	}
	s, tg := newScreen(t, wgpu.TextureFormatRGBA8Unorm, raster.AntialiasConfig{})
	ref := newReference(t)
	compose := render.Compose{Filter: render.FilterNearest}
	first, second := over(128, 0), over(128, 255)
	for _, tc := range []struct {
		name   string
		img    *raster.Image
		y0, y1 int
	}{
		{"alpha 0, 128 and 255", &first, 0, sh},
		{"only rows 10 to 19 change", &second, 10, 20},
	} {
		if err := s.Overlay(tc.img, tc.y0, tc.y1); err != nil {
			t.Fatal(err)
		}
		ref.Overlay(tc.img, tc.y0, tc.y1)
		s.Present(&world, compose)
		ref.Present(&world, compose)
		got := tg.read(t)
		if x, y, g, w, ok := differ(&got, ref.Frame(), 1); ok {
			t.Errorf("%s: pixel (%d, %d) is %v, rendersoft.Memory gives %v", tc.name, x, y, g, w)
		}
	}
}

// TestGrey takes colour away and gives it back.
func TestGrey(t *testing.T) {
	world := pattern(sw, sh, func(x, y int) [3]uint8 {
		return [3]uint8{uint8(x * 255 / sw), uint8(y * 255 / sh), uint8(255 - x*255/sw)}
	})
	over := raster.NewImage(sw, sh)
	for x := range sw {
		copy(over.Pix[4*x:], []uint8{255, 0, 0, uint8(255 * (x & 1))})
	}
	s, tg := newScreen(t, wgpu.TextureFormatRGBA8Unorm, raster.AntialiasConfig{})
	ref := newReference(t)
	if err := s.Overlay(&over, 0, sh); err != nil {
		t.Fatal(err)
	}
	ref.Overlay(&over, 0, sh)
	for _, grey := range []uint8{0, 255, 100, 0} {
		c := render.Compose{Filter: render.FilterNearest, Grey: grey}
		if err := s.Present(&world, c); err != nil {
			t.Fatal(err)
		}
		ref.Present(&world, c)
		got := tg.read(t)
		if x, y, g, w, ok := differ(&got, ref.Frame(), 1); ok { // GPUs may round either way.
			t.Errorf("grey %d: pixel (%d, %d) is %v, rendersoft.Memory gives %v", grey, x, y, g, w)
		}
	}
}

// TestResize checks that the overlay is kept while the size stays and cleared when it changes.
func TestResize(t *testing.T) {
	world := pattern(sw, sh, func(x, y int) [3]uint8 { return [3]uint8{10, 20, 30} })
	red := pattern(sw, sh, func(x, y int) [3]uint8 { return [3]uint8{255, 0, 0} })
	s, tg := newScreen(t, wgpu.TextureFormatRGBA8Unorm, raster.AntialiasConfig{})
	if err := s.Overlay(&red, 0, sh); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		resize [][2]int
		want   *raster.Image
	}{
		{"same size keeps the overlay", [][2]int{{sw, sh}}, &red},
		{"zero shows nothing, then a new size clears it", [][2]int{{0, 0}, {sw, sh}}, &world},
	} {
		for _, r := range tc.resize {
			if err := s.Resize(r[0], r[1]); err != nil {
				t.Fatal(err)
			}
			if w, h := s.Size(); w != r[0] || h != r[1] {
				t.Fatalf("%s: size %d×%d after Resize(%d, %d)", tc.name, w, h, r[0], r[1])
			}
		}
		if err := s.Present(&world, render.Compose{Filter: render.FilterNearest}); err != nil {
			t.Fatal(err)
		}
		got := tg.read(t)
		if x, y, g, w, ok := differ(&got, tc.want, 0); ok {
			t.Errorf("%s: pixel (%d, %d) is %v, want %v", tc.name, x, y, g, w)
		}
	}
}

// TestSRGB checks that colours reach an sRGB target as they are: the shader decodes what the
// target encodes.
func TestSRGB(t *testing.T) {
	world := pattern(sw, sh, func(x, y int) [3]uint8 { return gray(uint8(x * 4)) })
	s, tg := newScreen(t, wgpu.TextureFormatRGBA8UnormSrgb, raster.AntialiasConfig{})
	if err := s.Present(&world, render.Compose{Filter: render.FilterNearest}); err != nil {
		t.Fatal(err)
	}
	got := tg.read(t)
	if x, y, g, w, ok := differ(&got, &world, 1); ok {
		t.Errorf("pixel (%d, %d) is %v, want %v", x, y, g, w)
	}
}

func TestPresentAllocs(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("the wgpu package allocates in every call into JavaScript")
	}
	s, _ := newScreen(t, wgpu.TextureFormatRGBA8Unorm, raster.AntialiasConfig{})
	world := pattern(sw/2, sh/2, func(x, y int) [3]uint8 { return gray(uint8(x ^ y)) })
	over := raster.NewImage(sw, sh)
	c := render.Compose{Antialias: render.AntialiasEdge}
	frame := func() {
		c.Grey++
		s.Overlay(&over, 0, 8)
		s.Present(&world, c)
	}
	frame()
	if n := testing.AllocsPerRun(20, frame); n != 0 {
		t.Errorf("%v allocations a frame", n)
	}
	device(t).Poll(true, nil)
}

func TestErrors(t *testing.T) {
	var s Screen
	img := raster.NewImage(4, 4)
	for _, cfg := range []Config{
		{},
		{Format: wgpu.TextureFormatRGBA8Unorm},
		{Device: new(wgpu.Device)}, // No format.
		{Device: new(wgpu.Device), Surface: new(wgpu.Surface), Format: 1}, // No adapter.
		{Device: new(wgpu.Device), Adapter: new(wgpu.Adapter), Format: 1}, // An adapter, no surface.
	} {
		if err := s.Configure(cfg); !errors.Is(err, errConfig) {
			t.Errorf("Configure %+v: %v", cfg, err)
		}
	}
	if err := s.Present(&img, render.Compose{}); !errors.Is(err, errConfig) {
		t.Errorf("Present unconfigured: %v", err)
	}
	if err := s.Overlay(&img, 0, 4); !errors.Is(err, errConfig) {
		t.Errorf("Overlay unconfigured: %v", err)
	}
	if err := s.Resize(4, 4); !errors.Is(err, errConfig) {
		t.Errorf("Resize unconfigured: %v", err)
	}

	c, _ := newScreen(t, wgpu.TextureFormatRGBA8Unorm, raster.AntialiasConfig{})
	full := raster.NewImage(sw, sh)
	for name, err := range map[string]error{
		"unknown filter":        c.Present(&img, render.Compose{Filter: render.FilterNearest + 1}),
		"unknown antialias":     c.Present(&img, render.Compose{Antialias: render.AntialiasEdge + 1}),
		"overlay size":          c.Overlay(&img, 0, 4),
		"overlay rows after":    c.Overlay(&full, 0, sh+1),
		"overlay rows before":   c.Overlay(&full, -1, 2),
		"overlay rows reversed": c.Overlay(&full, 5, 4),
		"negative size":         c.Resize(-1, 4),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	c.Target(nil)
	if err := c.Present(&img, render.Compose{}); !errors.Is(err, errTarget) {
		t.Errorf("no target: %v", err)
	}
}

func TestPicks(t *testing.T) {
	srgb, unorm := wgpu.TextureFormatBGRA8UnormSrgb, wgpu.TextureFormatRGBA8Unorm
	bgra := wgpu.TextureFormatBGRA8Unorm
	for _, tc := range []struct {
		formats   []wgpu.TextureFormat
		preferred string
		want      wgpu.TextureFormat
	}{
		{[]wgpu.TextureFormat{srgb, unorm}, "", unorm},
		{[]wgpu.TextureFormat{srgb}, "", srgb},
		{[]wgpu.TextureFormat{bgra, unorm}, "rgba8unorm", unorm}, // The browser's preference.
		{[]wgpu.TextureFormat{bgra, unorm}, "rgba16float", bgra}, // A preference not offered.
	} {
		if f := pickFormat(tc.formats, tc.preferred); f != tc.want {
			t.Errorf("formats %v preferring %q: %v, want %v", tc.formats, tc.preferred, f, tc.want)
		}
	}
	fifo, mailbox, immediate := wgpu.PresentModeFifo, wgpu.PresentModeMailbox, wgpu.PresentModeImmediate
	if m := pickPresentMode([]wgpu.PresentMode{fifo, immediate, mailbox}); m != mailbox {
		t.Errorf("present mode %v, want %v", m, mailbox)
	}
	if m := pickPresentMode([]wgpu.PresentMode{immediate}); m != fifo {
		t.Errorf("present mode without mailbox %v, want %v", m, fifo)
	}
}

// BenchmarkPresent shows a 768×432 world on a 1920×1080 screen, waiting for the GPU each frame.
func BenchmarkPresent(b *testing.B) {
	for _, aa := range []render.Antialias{render.AntialiasOff, render.AntialiasEdge} {
		b.Run(aa.String(), func(b *testing.B) {
			d := device(b)
			tex, err := d.TryCreateTexture(&wgpu.TextureDescriptor{
				Usage: wgpu.TextureUsageRenderAttachment, Dimension: wgpu.TextureDimension2D,
				Size:   wgpu.Extent3D{Width: 1920, Height: 1080, DepthOrArrayLayers: 1},
				Format: wgpu.TextureFormatRGBA8Unorm, MipLevelCount: 1, SampleCount: 1,
			})
			if err != nil {
				b.Fatal(err)
			}
			defer tex.Release()
			view := tex.CreateView(nil)
			defer view.Release()
			var s Screen
			if err := s.Configure(Config{Device: d, Format: wgpu.TextureFormatRGBA8Unorm}); err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			s.Resize(1920, 1080)
			s.Target(view)
			rng := rand.New(rand.NewPCG(3, 4))
			world := pattern(768, 432, func(x, y int) [3]uint8 {
				return gray(uint8(255 * b2u((x/(9+rng.IntN(2))+y/7)%2 == 0)))
			})
			for b.Loop() {
				if err := s.Present(&world, render.Compose{Antialias: aa}); err != nil {
					b.Fatal(err)
				}
				d.Poll(true, nil)
			}
		})
	}
}
