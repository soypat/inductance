package render

import (
	"math"
	"unsafe"
)

// Size converts a bounding radius at a view depth into the pixels it covers on screen. Make one
// per camera and frame with [Camera.Size]; it is a value that every culling worker reads. The
// zero Size covers no pixels.
type Size struct {
	k     float32 // Pixels per world unit: at view depth 1 in perspective, at every depth in orthographic.
	near  float32 // Least depth divided by: a sphere around the eye covers the screen, it does not vanish.
	persp bool    // Divide by depth. False in the orthographic and in the zero Size.
}

// Size returns the Size of c on a screen h pixels high: the whole screen, not a band of it.
func (c *Camera) Size(h int) Size {
	if c.FovY == 0 {
		return Size{k: float32(h) / c.OrthoHeight}
	}
	t := float32(math.Tan(float64(c.FovY) / 2))
	return Size{k: float32(h) / (2 * t), near: c.Near, persp: true}
}

// Pixels returns how many pixels the radius r of a sphere spans on screen with its centre at view
// depth d, the distance along the camera's view direction. Depths below the camera's Near count
// as Near. The distance to the eye may stand in for d: never less than the depth, it covers fewer
// pixels only towards the edges of the screen. Orthographic cameras ignore d.
func (s Size) Pixels(r, d float32) float32 {
	if !s.persp {
		return s.k * r
	}
	if d < s.near { // Not max, whose care for NaN and -0 costs 9 instructions here.
		d = s.near
	}
	return s.k * r / d
}

// IconID names an icon. The game assigns them, as it does MeshIDs; in an icon pass the icon
// travels in a [Key]'s mesh field.
type IconID uint16

// MaxLevels bounds the meshes of a [LOD].
const MaxLevels = 4

// LOD is how one def is drawn at each size on screen: a table per def that the game fills at load
// and culling workers read. It is plain data, 20 bytes. A def drawn at one level whose MinPixels
// is 0 draws that mesh at every size, as if it had no levels. The zero LOD draws nothing.
type LOD struct {
	Mesh [MaxLevels]MeshID // Most detailed first.
	// MinPixels holds, for each level, the least radius in pixels at which it draws. It decreases
	// from level to level.
	MinPixels [MaxLevels]uint16
	Levels    uint8  // Levels used, up to MaxLevels.
	HasIcon   uint8  // 1: below the last level draw Icon; 0: draw nothing.
	Icon      IconID // The icon drawn below the last level when HasIcon is 1.
}

var _ = [1]byte{}[unsafe.Sizeof(LOD{})-20] // LOD must stay 20 bytes: one per def, read by every worker.

// Pick returns the level to draw for an instance whose radius covers px pixels: the first level
// whose MinPixels px reaches, Levels for the icon, or -1 for nothing. It panics if Levels exceeds
// MaxLevels: the table comes from the program or a validated asset, not from players.
func (l *LOD) Pick(px float32) int {
	for i, m := range l.MinPixels[:l.Levels] {
		if px >= float32(m) {
			return i
		}
	}
	if l.HasIcon != 0 {
		return int(l.Levels)
	}
	return -1
}
