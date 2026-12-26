//go:build !js

package presentwgpu

// preferredFormat returns "": natively the surface's own list of formats is all there is.
func preferredFormat() string { return "" }
