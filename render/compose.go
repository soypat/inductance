package render

//go:generate stringer -type=Filter,Antialias -linecomment -output=compose_string.go

// Filter is how a picture is scaled to the screen.
type Filter uint8

const (
	// FilterLinear blends the nearest pixels: a smooth picture.
	FilterLinear Filter = iota // linear
	// FilterNearest keeps pixels square: a blocky look.
	FilterNearest // nearest
)

// Antialias is how the steps along edges are smoothed when a frame is presented.
type Antialias uint8

const (
	// AntialiasOff leaves edges as they were painted.
	AntialiasOff Antialias = iota // off
	// AntialiasEdge smooths them with a pass over the finished world picture, FXAA's way, before
	// the overlay goes over it, so text stays sharp. A GPU backend may meet it with multisampling
	// instead.
	AntialiasEdge // edge
)

// Compose says how a frame's world picture reaches the screen: smoothed as Antialias says, scaled
// once to the screen with Filter, its colours taken away as Grey says, and the overlay drawn over
// it. The same values serve every backend. It holds no memory. The zero value is linear, not
// smoothed, and in full colour.
type Compose struct {
	Filter    Filter
	Antialias Antialias
	// Grey is how much of the world's colour is taken away, in 255ths: at 255 each pixel is the
	// grey as bright as it was. The overlay keeps its colours.
	Grey uint8
}
