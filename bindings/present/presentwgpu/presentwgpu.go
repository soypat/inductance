// Package presentwgpu shows the software backend's frames with WebGPU, natively through
// wgpu-native and in the browser through navigator.gpu, with the same code. It implements
// [rendersoft.Screen]: each frame the world picture is uploaded to a texture, smoothed by an FXAA pass
// on the GPU if asked, scaled once to the screen, and the overlay laid over it.
//
// The FXAA pass is raster.Antialias in WGSL, integer for integer: both give the same pixels, and
// the tests hold them to it. A browser without WebGPU falls back to presentdom.Screen, which runs
// raster.Antialias on the CPU.
//
// The package is the first piece of the engine's WebGPU backend: its device, textures and shaders
// are those a GPU renderer will draw the world with, straight into the world texture.
package presentwgpu

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/oliverbestmann/webgpu/wgpu"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
	"github.com/soypat/inductance/render/rendersoft"
)

var _ rendersoft.Screen = (*Screen)(nil)

//go:embed present.wgsl
var shader string

var (
	errConfig  = errors.New("presentwgpu: invalid configuration")
	errCompose = errors.New("presentwgpu: unknown filter or antialias")
	errOverlay = errors.New("presentwgpu: overlay rows out of the screen or image of another size")
	errTarget  = errors.New("presentwgpu: no target to draw to")
)

// Config configures a [Screen].
type Config struct {
	// Device draws the frames. Required. The caller's: it is the device a GPU renderer would
	// share.
	Device *wgpu.Device
	// Queue is the device's queue. nil gets it from the device.
	Queue *wgpu.Queue
	// Surface is a window's, as from the wgpuglfw package, or a canvas's, from
	// wgpu.SurfaceDescriptor{Canvas: canvas} in the browser. The caller releases it. nil draws
	// to the view given to [Screen.Target] instead, as tests do.
	Surface *wgpu.Surface
	// Adapter tells the formats Surface takes. Required with Surface.
	Adapter *wgpu.Adapter
	// Format is that of the views given to Target. Required without Surface.
	Format wgpu.TextureFormat
	// Antialias configures the edge pass, as it does raster.Antialias.
	Antialias raster.AntialiasConfig
}

// greySize is the size of the uniform buffer, in bytes: an f32.
const greySize = 4

// texture is a texture of the screen and its view.
type texture struct {
	tex  *wgpu.Texture
	view *wgpu.TextureView
	w, h int
}

func (t *texture) release() {
	release(t.view)
	release(t.tex)
	*t = texture{}
}

// Screen shows the software backend's frames with WebGPU, implementing [rendersoft.Screen]. It holds
// three textures: the world, the world smoothed (made the first time Antialias asks for it),
// and the overlay. They are made again only when a size changes. A frame uploads the world,
// encodes one pass, or two with Antialias, and submits without waiting.
//
// Use it from one goroutine. In the browser, never from a JavaScript callback: see the wgpu
// package's documentation.
type Screen struct {
	device   *wgpu.Device
	queue    *wgpu.Queue
	ownQueue bool // The queue was got from the device and must be released.
	surface  *wgpu.Surface
	surfCfg  wgpu.SurfaceConfiguration
	format   wgpu.TextureFormat
	target   *wgpu.TextureView // Drawn to without a surface.

	module         *wgpu.ShaderModule
	pictureLayout  *wgpu.BindGroupLayout // Group 0: picture and overlay.
	samplerLayout  *wgpu.BindGroupLayout // Group 1: the sampler and grey.
	fxaaLayout     *wgpu.PipelineLayout
	composeLayout  *wgpu.PipelineLayout
	fxaa           *wgpu.RenderPipeline // Draws the smoothed texture.
	compose        *wgpu.RenderPipeline // Draws the target.
	samplers       [2]*wgpu.Sampler     // By render.Filter.
	samplerGroups  [2]*wgpu.BindGroup
	grey           *wgpu.Buffer   // How much colour is taken away.
	greyBytes      [greySize]byte // What to write there.
	greyWrote      uint8          // The render.Compose.Grey that is there.
	world          texture
	smoothed       texture
	overlay        texture
	worldGroup     *wgpu.BindGroup // world and overlay.
	smoothedGroup  *wgpu.BindGroup // smoothed and overlay.
	groupsOutdated bool            // A texture of the groups was made again.
}

// Configure creates the screen's shader, pipelines and samplers, releasing what it held. Call
// [Screen.Resize] before the first frame.
func (s *Screen) Configure(cfg Config) (err error) {
	if cfg.Device == nil || (cfg.Surface != nil) == (cfg.Adapter == nil) || (cfg.Surface == nil && cfg.Format == wgpu.TextureFormatUndefined) {
		return errConfig
	}
	s.Close()
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	*s = Screen{device: cfg.Device, queue: cfg.Queue, surface: cfg.Surface, format: cfg.Format}
	if s.queue == nil {
		s.queue, s.ownQueue = cfg.Device.GetQueue(), true
	}
	if cfg.Surface != nil {
		caps := cfg.Surface.GetCapabilities(cfg.Adapter)
		if len(caps.Formats) == 0 || len(caps.AlphaModes) == 0 {
			return errConfig // The adapter cannot present to the surface.
		}
		s.format = pickFormat(caps.Formats, preferredFormat())
		s.surfCfg = wgpu.SurfaceConfiguration{
			Usage:       wgpu.TextureUsageRenderAttachment,
			Format:      s.format,
			PresentMode: pickPresentMode(caps.PresentModes),
			AlphaMode:   caps.AlphaModes[0],
		}
	}
	aa := cfg.Antialias
	contrast, reach := int(aa.Contrast), int(aa.Reach)
	if contrast == 0 {
		contrast = raster.AntialiasContrast
	}
	if reach == 0 {
		reach = raster.AntialiasReach
	}
	srgb := s.format == wgpu.TextureFormatRGBA8UnormSrgb || s.format == wgpu.TextureFormatBGRA8UnormSrgb
	src := "const CONTRAST: i32 = " + strconv.Itoa(contrast) + ";\nconst REACH: i32 = " + strconv.Itoa(reach) +
		";\nconst SRGB = " + strconv.FormatBool(srgb) + ";\n" + shader
	if s.module, err = s.device.TryCreateShaderModule(&wgpu.ShaderModuleDescriptor{
		Label:      "presentwgpu",
		WGSLSource: &wgpu.ShaderSourceWGSL{Code: src},
	}); err != nil {
		return err
	}
	if s.pictureLayout, err = s.device.TryCreateBindGroupLayout(&wgpu.BindGroupLayoutDescriptor{
		Label: "presentwgpu picture",
		Entries: []wgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: wgpu.ShaderStageFragment, Texture: wgpu.TextureBindingLayout{SampleType: wgpu.TextureSampleTypeFloat, ViewDimension: wgpu.TextureViewDimension2D}},
			{Binding: 1, Visibility: wgpu.ShaderStageFragment, Texture: wgpu.TextureBindingLayout{SampleType: wgpu.TextureSampleTypeUnfilterableFloat, ViewDimension: wgpu.TextureViewDimension2D}},
		},
	}); err != nil {
		return err
	}
	if s.samplerLayout, err = s.device.TryCreateBindGroupLayout(&wgpu.BindGroupLayoutDescriptor{
		Label: "presentwgpu sampler",
		Entries: []wgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: wgpu.ShaderStageFragment, Sampler: wgpu.SamplerBindingLayout{Type: wgpu.SamplerBindingTypeFiltering}},
			{Binding: 1, Visibility: wgpu.ShaderStageFragment, Buffer: wgpu.BufferBindingLayout{Type: wgpu.BufferBindingTypeUniform, MinBindingSize: greySize}},
		},
	}); err != nil {
		return err
	}
	if s.fxaaLayout, err = s.device.TryCreatePipelineLayout(&wgpu.PipelineLayoutDescriptor{
		Label:            "presentwgpu fxaa",
		BindGroupLayouts: []*wgpu.BindGroupLayout{s.pictureLayout},
	}); err != nil {
		return err
	}
	if s.composeLayout, err = s.device.TryCreatePipelineLayout(&wgpu.PipelineLayoutDescriptor{
		Label:            "presentwgpu compose",
		BindGroupLayouts: []*wgpu.BindGroupLayout{s.pictureLayout, s.samplerLayout},
	}); err != nil {
		return err
	}
	if s.fxaa, err = s.pipeline("presentwgpu fxaa", s.fxaaLayout, "fs_fxaa", wgpu.TextureFormatRGBA8Unorm); err != nil {
		return err
	}
	if s.compose, err = s.pipeline("presentwgpu compose", s.composeLayout, "fs_compose", s.format); err != nil {
		return err
	}
	if s.grey, err = s.device.TryCreateBuffer(&wgpu.BufferDescriptor{
		Label: "presentwgpu grey",
		Usage: wgpu.BufferUsageUniform | wgpu.BufferUsageCopyDst,
		Size:  greySize, // Zeroed: in full colour.
	}); err != nil {
		return err
	}
	for f, mode := range [2]wgpu.FilterMode{render.FilterLinear: wgpu.FilterModeLinear, render.FilterNearest: wgpu.FilterModeNearest} {
		if s.samplers[f], err = s.device.TryCreateSampler(&wgpu.SamplerDescriptor{
			Label:         "presentwgpu " + render.Filter(f).String(),
			AddressModeU:  wgpu.AddressModeClampToEdge,
			AddressModeV:  wgpu.AddressModeClampToEdge,
			AddressModeW:  wgpu.AddressModeClampToEdge,
			MagFilter:     mode,
			MinFilter:     mode,
			MipmapFilter:  wgpu.MipmapFilterModeNearest,
			LodMaxClamp:   32,
			MaxAnisotropy: 1,
		}); err != nil {
			return err
		}
		if s.samplerGroups[f], err = s.device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
			Label:   "presentwgpu " + render.Filter(f).String(),
			Layout:  s.samplerLayout,
			Entries: []wgpu.BindGroupEntry{{Binding: 0, Sampler: s.samplers[f]}, {Binding: 1, Buffer: s.grey, Size: greySize}},
		}); err != nil {
			return err
		}
	}
	return nil
}

// pipeline creates a render pipeline drawing one triangle over a target of format with the
// fragment entry point fs.
func (s *Screen) pipeline(label string, layout *wgpu.PipelineLayout, fs string, format wgpu.TextureFormat) (*wgpu.RenderPipeline, error) {
	return s.device.TryCreateRenderPipeline(&wgpu.RenderPipelineDescriptor{
		Label:       label,
		Layout:      layout,
		Vertex:      wgpu.VertexState{Module: s.module, EntryPoint: "vs_full"},
		Primitive:   wgpu.PrimitiveState{Topology: wgpu.PrimitiveTopologyTriangleList, FrontFace: wgpu.FrontFaceCCW, CullMode: wgpu.CullModeNone},
		Multisample: wgpu.MultisampleState{Count: 1, Mask: 0xFFFFFFFF},
		Fragment: &wgpu.FragmentState{
			Module:     s.module,
			EntryPoint: fs,
			Targets:    []wgpu.ColorTargetState{{Format: format, WriteMask: wgpu.ColorWriteMaskAll}},
		},
	})
}

// Format returns the format of the textures the screen draws to: the surface's, or Config.Format.
func (s *Screen) Format() wgpu.TextureFormat { return s.format }

// Resize makes the screen w by h device pixels: the window's framebuffer, or the canvas's
// backing size. It configures the surface and makes the overlay that size, cleared, when the
// size changes. A size of zero, as of a minimized window, shows nothing until the next Resize.
func (s *Screen) Resize(w, h int) error {
	if s.device == nil || w < 0 || h < 0 {
		return errConfig
	}
	if w == s.overlay.w && h == s.overlay.h {
		return nil
	}
	s.overlay.release()
	if w == 0 || h == 0 {
		return nil
	}
	if s.surface != nil {
		s.surfCfg.Width, s.surfCfg.Height = uint32(w), uint32(h)
		s.surface.Configure(s.device, &s.surfCfg)
	}
	return s.remake(&s.overlay, "presentwgpu overlay", wgpu.TextureUsageTextureBinding|wgpu.TextureUsageCopyDst, w, h)
}

// Target sets the view the next frames draw to, without a surface. It is the screen's size and
// of Config.Format.
func (s *Screen) Target(view *wgpu.TextureView) { s.target = view }

// Size returns the screen's size, as last given to Resize.
func (s *Screen) Size() (w, h int) { return s.overlay.w, s.overlay.h }

// Overlay uploads rows y0 to y1-1 of img, the screen's size, to the overlay.
func (s *Screen) Overlay(img *raster.Image, y0, y1 int) error {
	if s.device == nil {
		return errConfig
	}
	if img.W != s.overlay.w || img.H != s.overlay.h || y0 < 0 || y1 > img.H || y0 > y1 {
		return errOverlay
	}
	if y0 == y1 {
		return nil
	}
	return s.write(&s.overlay, img, y0, y1)
}

// Present draws world, of any size, to the screen as c says: smoothed or not, scaled to the
// screen, the overlay over it. With a surface it shows the frame; in the browser the page shows
// it when the frame's callback returns. After a surface error, i.e. outdated or lost, the
// surface is configured again: draw again next frame.
func (s *Screen) Present(world *raster.Image, c render.Compose) error {
	if s.device == nil {
		return errConfig
	}
	if c.Filter > render.FilterNearest || c.Antialias > render.AntialiasEdge {
		return errCompose
	}
	if s.overlay.tex == nil || world.W <= 0 || world.H <= 0 {
		return nil // Nothing to show, or nowhere to show it.
	}
	const usage = wgpu.TextureUsageTextureBinding | wgpu.TextureUsageCopyDst
	if world.W != s.world.w || world.H != s.world.h {
		if err := s.remake(&s.world, "presentwgpu world", usage, world.W, world.H); err != nil {
			return err
		}
	}
	smooth := c.Antialias == render.AntialiasEdge
	if smooth && (world.W != s.smoothed.w || world.H != s.smoothed.h) {
		if err := s.remake(&s.smoothed, "presentwgpu smoothed", wgpu.TextureUsageTextureBinding|wgpu.TextureUsageRenderAttachment, world.W, world.H); err != nil {
			return err
		}
	}
	if s.groupsOutdated {
		if err := s.makeGroups(); err != nil {
			return err
		}
	}
	if err := s.write(&s.world, world, 0, world.H); err != nil {
		return err
	}
	if s.surface == nil {
		if s.target == nil {
			return errTarget
		}
		return s.draw(s.target, c)
	}
	err := s.presentSurface(c)
	if err != nil {
		s.surface.Configure(s.device, &s.surfCfg)
	}
	return err
}

func (s *Screen) presentSurface(c render.Compose) error {
	st, err := s.surface.TryGetCurrentTexture()
	if err != nil {
		return err
	}
	tex, ok := st.Get()
	if !ok {
		if tex != nil {
			tex.Release()
		}
		return fmt.Errorf("presentwgpu: surface texture status %v", st.Status)
	}
	defer tex.Release() // After Present.
	view, err := tex.TryCreateView(nil)
	if err != nil {
		return err
	}
	defer view.Release()
	if err := s.draw(view, c); err != nil {
		return err
	}
	s.surface.Present()
	return nil
}

// draw encodes the frame's passes to target and submits them.
func (s *Screen) draw(target *wgpu.TextureView, c render.Compose) error {
	if c.Grey != s.greyWrote {
		binary.LittleEndian.PutUint32(s.greyBytes[:], math.Float32bits(float32(c.Grey)/255))
		if err := s.queue.TryWriteBuffer(s.grey, 0, s.greyBytes[:]); err != nil {
			return err
		}
		s.greyWrote = c.Grey
	}
	enc, err := s.device.TryCreateCommandEncoder(nil)
	if err != nil {
		return err
	}
	defer enc.Release()
	picture := s.worldGroup
	if c.Antialias == render.AntialiasEdge {
		if err := s.pass(enc, s.smoothed.view, s.fxaa, s.worldGroup, nil); err != nil {
			return err
		}
		picture = s.smoothedGroup
	}
	if err := s.pass(enc, target, s.compose, picture, s.samplerGroups[c.Filter]); err != nil {
		return err
	}
	cmds, err := enc.TryFinish(nil)
	if err != nil {
		return err
	}
	s.queue.Submit(cmds)
	cmds.Release()
	return nil
}

// pass encodes a pass drawing the triangle over target with pipeline and bind groups g0 and g1,
// if not nil.
func (s *Screen) pass(enc *wgpu.CommandEncoder, target *wgpu.TextureView, pipeline *wgpu.RenderPipeline, g0, g1 *wgpu.BindGroup) error {
	p := enc.BeginRenderPass(&wgpu.RenderPassDescriptor{ColorAttachments: []wgpu.RenderPassColorAttachment{{
		View: target, LoadOp: wgpu.LoadOpClear, StoreOp: wgpu.StoreOpStore, ClearValue: wgpu.Color{A: 1},
	}}})
	p.SetPipeline(pipeline)
	p.SetBindGroup(0, g0, nil)
	if g1 != nil {
		p.SetBindGroup(1, g1, nil)
	}
	p.Draw(3, 1, 0, 0)
	err := p.TryEnd()
	p.Release()
	return err
}

// write uploads rows y0 to y1-1 of img to t, of img's size.
func (s *Screen) write(t *texture, img *raster.Image, y0, y1 int) error {
	return s.queue.TryWriteTexture(
		&wgpu.TexelCopyTextureInfo{Texture: t.tex, Origin: wgpu.Origin3D{Y: uint32(y0)}, Aspect: wgpu.TextureAspectAll},
		img.Pix[y0*img.Stride:(y1-1)*img.Stride+4*img.W],
		&wgpu.TexelCopyBufferLayout{BytesPerRow: uint32(img.Stride), RowsPerImage: uint32(y1 - y0)},
		&wgpu.Extent3D{Width: uint32(img.W), Height: uint32(y1 - y0), DepthOrArrayLayers: 1},
	)
}

// remake replaces t with a w by h RGBA texture of usage. The bind groups are made again before
// the next frame.
func (s *Screen) remake(t *texture, label string, usage wgpu.TextureUsage, w, h int) error {
	t.release()
	s.groupsOutdated = true
	tex, err := s.device.TryCreateTexture(&wgpu.TextureDescriptor{
		Label:         label,
		Usage:         usage,
		Dimension:     wgpu.TextureDimension2D,
		Size:          wgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1},
		Format:        wgpu.TextureFormatRGBA8Unorm,
		MipLevelCount: 1,
		SampleCount:   1,
	})
	if err != nil {
		return err
	}
	view, err := tex.TryCreateView(nil)
	if err != nil {
		tex.Release()
		return err
	}
	*t = texture{tex: tex, view: view, w: w, h: h}
	return nil
}

// makeGroups makes the bind groups of the world and of the smoothed world, each with the
// overlay.
func (s *Screen) makeGroups() (err error) {
	release(s.worldGroup)
	release(s.smoothedGroup)
	s.worldGroup, s.smoothedGroup = nil, nil
	group := func(picture *texture) (*wgpu.BindGroup, error) {
		if picture.view == nil {
			return nil, nil
		}
		return s.device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
			Label:  "presentwgpu picture",
			Layout: s.pictureLayout,
			Entries: []wgpu.BindGroupEntry{
				{Binding: 0, TextureView: picture.view},
				{Binding: 1, TextureView: s.overlay.view},
			},
		})
	}
	if s.worldGroup, err = group(&s.world); err != nil {
		return err
	}
	if s.smoothedGroup, err = group(&s.smoothed); err != nil {
		return err
	}
	s.groupsOutdated = false
	return nil
}

// Close releases the screen's WebGPU objects, not the caller's. Configure makes it usable again.
func (s *Screen) Close() {
	release(s.worldGroup)
	release(s.smoothedGroup)
	s.world.release()
	s.smoothed.release()
	s.overlay.release()
	for i := range s.samplers {
		release(s.samplerGroups[i])
		release(s.samplers[i])
	}
	release(s.grey)
	release(s.compose)
	release(s.fxaa)
	release(s.composeLayout)
	release(s.fxaaLayout)
	release(s.samplerLayout)
	release(s.pictureLayout)
	release(s.module)
	if s.ownQueue {
		release(s.queue)
	}
	*s = Screen{}
}

// pickFormat returns the format named preferred, as WebGPU names it, if formats has it: the
// browser's own, which it shows without a copy. Otherwise a format storing colours as they are,
// if there is one: sRGB formats encode what the shader writes, which the shader must then decode
// first.
func pickFormat(formats []wgpu.TextureFormat, preferred string) wgpu.TextureFormat {
	for _, f := range formats {
		if preferred != "" && f.String() == preferred {
			return f
		}
	}
	for _, f := range formats {
		if f == wgpu.TextureFormatBGRA8Unorm || f == wgpu.TextureFormatRGBA8Unorm {
			return f
		}
	}
	return formats[0]
}

// pickPresentMode returns mailbox if supported, else FIFO, which every surface supports: the
// newest frame replaces those not shown yet, without waiting, so a game's own pacing decides.
// Mailbox never waits for the screen: a game without a frame limit then draws as fast as it can.
// Limit frames to the monitor's refresh rate, as zombies does.
func pickPresentMode(modes []wgpu.PresentMode) wgpu.PresentMode {
	if slices.Contains(modes, wgpu.PresentModeMailbox) {
		return wgpu.PresentModeMailbox
	}
	return wgpu.PresentModeFifo
}

// release releases WebGPU object p, if not nil.
func release[T any, P interface {
	*T
	Release()
}](p P) {
	if p != nil {
		p.Release()
	}
}
