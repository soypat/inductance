// Package render holds the backend-neutral vocabulary of drawing: where models are and what the
// camera sees. The WebGPU and software backends consume the same values.
//
// The world is right-handed and Z-up: the ground is the XY plane, where the simulation's 2D
// positions live, and height is Z. Cameras look down -Z in view space with +Y up the screen, and
// clip space is WebGPU's: x and y in [-w, w], z in [0, w]. Matrices multiply column vectors, so
// a model-view-projection is MulMat4(ViewProj, model). Mat4 stores rows: a backend uploading to
// WGSL, which reads columns, sends m.Transpose().Array().
package render

import (
	"unsafe"

	"github.com/soypat/geometry/ms3"
)

// Transform places a model in the world: scale uniformly, rotate, then translate. It is the
// 32-byte per-instance transform that the GPU backend uploads as is: a vec4 and a vec3 with the
// scale in its fourth slot.
type Transform struct {
	Rot ms3.Quat // Unit quaternion.
	// Pos is the world position. It is not an ms3.Vec, whose GPU padding would make Transform
	// 36 bytes; [NewTransform] and [Transform.Position] convert.
	Pos   [3]float32
	Scale float32
}

var _ = [1]byte{}[unsafe.Sizeof(Transform{})-32] // Transform must stay 32 bytes for GPU layouts.

// NewTransform returns the transform that scales by scale, rotates by rot and moves to pos.
func NewTransform(pos ms3.Vec, rot ms3.Quat, scale float32) Transform {
	return Transform{Rot: rot, Pos: [3]float32{pos.X, pos.Y, pos.Z}, Scale: scale}
}

// Position returns the world position of t.
func (t Transform) Position() ms3.Vec { return ms3.Vec{X: t.Pos[0], Y: t.Pos[1], Z: t.Pos[2]} }

// Mat4 returns the model matrix of t: model space to world space.
func (t Transform) Mat4() ms3.Mat4 {
	rs := ms3.ScaleMat3(t.Rot.RotationMat3(), t.Scale).AsMat4()
	return ms3.MulMat4(ms3.TranslatingMat4(t.Position()), rs)
}

// Apply returns model point p in world space.
func (t Transform) Apply(p ms3.Vec) ms3.Vec {
	return ms3.Add(t.Rot.Rotate(ms3.Scale(t.Scale, p)), t.Position())
}

// Lerp returns the transform a fraction f of the way from t to b. Position and scale move
// linearly; the rotation takes the shorter arc, linearly interpolated and normalized, as the
// GPU backend's vertex shader does.
func (t Transform) Lerp(b Transform, f float32) Transform {
	if t.Rot.Dot(b.Rot) < 0 {
		b.Rot = b.Rot.Scale(-1) // The same rotation, on t's side of the quaternion sphere.
	}
	l := func(x, y float32) float32 { return x + f*(y-x) }
	return Transform{
		Rot:   ms3.QuatNlerp(t.Rot, b.Rot, f),
		Pos:   [3]float32{l(t.Pos[0], b.Pos[0]), l(t.Pos[1], b.Pos[1]), l(t.Pos[2], b.Pos[2])},
		Scale: l(t.Scale, b.Scale),
	}
}

// Poses gives the transform with which an instance slot is drawn this frame. It is how a
// backend that places models on the CPU learns where they are; implementations must not
// allocate.
//
// [PoseTable] is the standard implementation, laid out as the GPU backend's transform buffer.
// A game may instead compute poses from its own state, for example converting a fixed-point
// simulation's positions only for the instances it draws, which needs no table at all.
type Poses interface {
	// Poses sets dst[i] to the transform of the instance in slot items[i].Slot(). dst and items are
	// equally long, the caller's and valid during the call only. A slot may come more than once.
	Poses(dst []Transform, items []Item)
}

// PoseTable holds the transform of every slot at the last two simulation ticks, 64 bytes per
// slot, and draws them interpolated. The caller owns the slices; passing the same slice as both
// draws it as is.
type PoseTable struct {
	Prev, Curr []Transform
	Alpha      float32 // Fraction of a tick past Prev: 0 draws Prev, 1 draws Curr.
}

// Poses implements [Poses].
func (t *PoseTable) Poses(dst []Transform, items []Item) {
	for i, it := range items {
		slot := it.Slot()
		dst[i] = t.Prev[slot].Lerp(t.Curr[slot], t.Alpha)
	}
}

// Camera is a perspective or orthographic camera. It is plain data owned by the view: orbiting,
// panning and zooming are game policy that edits it.
type Camera struct {
	Eye, Target ms3.Vec // Where the camera is and the point it looks at.
	Up          ms3.Vec // World direction shown up the screen, usually {Z: 1}. Not parallel to Target-Eye.
	FovY        float32 // Vertical field of view in radians. Zero makes the camera orthographic.
	OrthoHeight float32 // World units seen top to bottom when FovY is zero.
	// Near and Far bound the view depth. Near must be positive. Software depth has 16 bits,
	// spread most densely near Near: keep Far/Near as small as the scene allows.
	Near, Far float32
}

// View returns the view matrix: world space to view space.
func (c *Camera) View() ms3.Mat4 { return ms3.LookAtMat4(c.Eye, c.Target, c.Up) }

// Projection returns the projection matrix for a viewport of the given width over height.
func (c *Camera) Projection(aspect float32) ms3.Mat4 {
	if c.FovY == 0 {
		h := c.OrthoHeight / 2
		w := h * aspect
		return ms3.OrthographicMat4(-w, w, -h, h, c.Near, c.Far)
	}
	return ms3.PerspectiveMat4(c.FovY, aspect, c.Near, c.Far)
}

// ViewProj returns Projection(aspect) × View: world space to clip space.
func (c *Camera) ViewProj(aspect float32) ms3.Mat4 {
	return ms3.MulMat4(c.Projection(aspect), c.View())
}
