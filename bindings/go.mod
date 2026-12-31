module github.com/soypat/inductance/bindings

go 1.26.3

require (
	github.com/ebitengine/oto/v3 v3.5.1
	github.com/go-gl/gl v0.0.0-20231021071112-07e5d0ea2e71
	github.com/go-gl/glfw/v3.4/glfw v0.1.0-pre.1.0.20260628091122-0bd588dc30cf
	github.com/oliverbestmann/webgpu v1.38.2-0.20261223213247-94cc0f978330
	github.com/soypat/geometry v0.0.0-20261223210445-4e117f0564c8
	github.com/soypat/inductance v0.0.0-00010101000000-000000000000
)

require (
	github.com/chewxy/math32 v1.12.1-0.20261230222316-8123d005d05d // indirect
	github.com/ebitengine/purego v0.11.0 // indirect
	github.com/jfreymuth/pulse v0.1.3 // indirect
	github.com/oliverbestmann/webgpu/libs-android v0.0.0-20261112101134-9fc0777bdf01 // indirect
	github.com/oliverbestmann/webgpu/libs-darwin v0.0.0-20261112101121-f12e930cb707 // indirect
	github.com/oliverbestmann/webgpu/libs-ios v0.0.0-20261112101124-0a18a0d4d894 // indirect
	github.com/oliverbestmann/webgpu/libs-linux v0.0.0-20261112101129-823eab7d2391 // indirect
	github.com/oliverbestmann/webgpu/libs-windows v0.0.0-20261112110423-e4fd7225cf83 // indirect
	golang.org/x/sys v0.47.0 // indirect
)

// The engine is developed in the same repository. Consumers of this module get the version
// required above; bump it to a published one when releasing.
replace github.com/soypat/inductance => ../
