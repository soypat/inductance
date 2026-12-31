// Presenting the software backend's frames. The Go side prepends the constants
//   const CONTRAST: i32; const REACH: i32; const SRGB: bool;
// Every pass draws one triangle that covers its target; @builtin(position) then gives each
// fragment's pixel centre, rows top first, as in raster.Image.

// The picture being smoothed or shown: the world, or the world smoothed by fs_fxaa.
@group(0) @binding(0) var picture: texture_2d<f32>;
// The overlay, the screen's size: non-premultiplied, alpha 0 shows the picture.
@group(0) @binding(1) var overlay: texture_2d<f32>;
// Linear or nearest, as render.Compose.Filter says.
@group(1) @binding(0) var pick: sampler;
// How much of the picture's colour is taken away, 0 to 1: render.Compose.Grey.
@group(1) @binding(1) var<uniform> grey: f32;

@vertex
fn vs_full(@builtin(vertex_index) i: u32) -> @builtin(position) vec4f {
	let p = vec2f(f32((i << 1u) & 2u), f32(i & 2u)); // (0,0), (2,0), (0,2).
	return vec4f(p * 2.0 - 1.0, 0.0, 1.0);
}

// The FXAA pass mirrors raster.Antialias step for step, in integers on the picture's bytes, so
// both give the same pixels. Read that type's documentation for what each step does.

var<private> size: vec2i;

// texel returns the bytes of the picture's pixel p, clamped to the picture.
fn texel(p: vec2i) -> vec4i {
	return vec4i(round(textureLoad(picture, clamp(p, vec2i(0), size - 1), 0) * 255.0));
}

fn luma(p: vec2i) -> i32 {
	let c = texel(p);
	return (77 * c.r + 150 * c.g + 29 * c.b) >> 8u;
}

// walk returns how many pixels from p, by step, the edge's step ends, REACH if not within room
// pixels nor REACH, and the difference found there.
fn walk(p: vec2i, step: vec2i, across: vec2i, room: i32, local: i32, grad: i32) -> vec2i {
	var delta = 0;
	for (var k = 1; k <= min(REACH, room); k++) {
		let q = p + step * k;
		delta = luma(q) + luma(q + across) - local;
		if 2 * abs(delta) >= grad {
			return vec2i(k, delta);
		}
	}
	return vec2i(REACH, delta);
}

@fragment
fn fs_fxaa(@builtin(position) pos: vec4f) -> @location(0) vec4f {
	size = vec2i(textureDimensions(picture));
	let p = vec2i(pos.xy);
	let here = texel(p);
	let m = luma(p);
	let n = luma(p + vec2i(0, -1));
	let s = luma(p + vec2i(0, 1));
	let w = luma(p + vec2i(-1, 0));
	let e = luma(p + vec2i(1, 0));
	let hi = max(max(max(m, n), max(s, w)), e);
	let span = hi - min(min(min(m, n), min(s, w)), e);
	if span < max(CONTRAST, hi >> 3u) {
		return vec4f(here) / 255.0;
	}
	let nw = luma(p + vec2i(-1, -1));
	let ne = luma(p + vec2i(1, -1));
	let sw = luma(p + vec2i(-1, 1));
	let se = luma(p + vec2i(1, 1));

	let along = abs(nw + sw - 2 * w) + 2 * abs(n + s - 2 * m) + abs(ne + se - 2 * e);
	let acrossRows = abs(nw + ne - 2 * n) + 2 * abs(w + e - 2 * m) + abs(sw + se - 2 * s);
	let horizontal = along >= acrossRows;

	var o: vec2i;
	var other: i32;
	var grad: i32;
	var step: vec2i;
	var back: i32;
	var fwd: i32;
	if horizontal {
		o = vec2i(0, -1);
		other = n;
		grad = abs(n - m);
		if abs(s - m) > grad {
			o = vec2i(0, 1);
			other = s;
			grad = abs(s - m);
		}
		step = vec2i(1, 0);
		back = p.x;
		fwd = size.x - 1 - p.x;
	} else {
		o = vec2i(-1, 0);
		other = w;
		grad = abs(w - m);
		if abs(e - m) > grad {
			o = vec2i(1, 0);
			other = e;
			grad = abs(e - m);
		}
		step = vec2i(0, 1);
		back = p.y;
		fwd = size.y - 1 - p.y;
	}

	let local = m + other;
	let endN = walk(p, -step, o, back, local, grad);
	let endP = walk(p, step, o, fwd, local, grad);
	var end = endP;
	if endN.x < endP.x {
		end = endN;
	}
	var edge = 0;
	if (end.y < 0) != (2 * m < local) {
		edge = 128 - end.x * 256 / (endN.x + endP.x);
	}

	let avg12 = 2 * (n + s + w + e) + nw + ne + sw + se;
	let o1 = min(abs(avg12 - 12 * m) * 256 / (12 * span), 256);
	let o2 = ((768 - 2 * o1) * o1 * o1) >> 16u;
	let sub = (o2 * o2 * 192) >> 16u;
	let f = max(edge, sub);
	let blended = (here * (256 - f) + texel(p + o) * f + 128) >> vec4u(8u);
	return vec4f(blended) / 255.0;
}

// The compose pass scales the picture to the screen with the sampler, takes colour from it, and
// lays the overlay over it.
@fragment
fn fs_compose(@builtin(position) pos: vec4f) -> @location(0) vec4f {
	let uv = pos.xy / vec2f(textureDimensions(overlay));
	let seen = textureSampleLevel(picture, pick, uv, 0.0).rgb;
	let world = mix(seen, vec3f(dot(seen, vec3f(77.0, 150.0, 29.0) / 256.0)), grey);
	let over = textureLoad(overlay, vec2i(pos.xy), 0);
	var c = mix(world, over.rgb, over.a);
	if SRGB {
		// The target encodes to sRGB; the bytes already are.
		c = select(pow((c + 0.055) / 1.055, vec3f(2.4)), c / 12.92, c <= vec3f(0.04045));
	}
	return vec4f(c, 1.0);
}
