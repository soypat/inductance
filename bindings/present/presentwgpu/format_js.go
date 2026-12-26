package presentwgpu

import "syscall/js"

// preferredFormat returns the browser's canvas format, which it shows without a copy.
func preferredFormat() string {
	gpu := js.Global().Get("navigator").Get("gpu")
	if !gpu.Truthy() {
		return ""
	}
	return gpu.Call("getPreferredCanvasFormat").String()
}
