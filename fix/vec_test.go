package fix

import "testing"

func TestVec2(t *testing.T) {
	v := func(x, y Q) Vec2 { return Vec2{x, y} }
	tests := []struct {
		name      string
		got, want Vec2
	}{
		{"polar +x", Polar(0, Int(3)), v(Int(3), 0)},
		{"polar +y", Polar(Deg90, Int(2)), v(0, Int(2))},
		{"polar -x", Polar(Deg180, One), v(-One, 0)},
		{"rotate quarter turn", v(Int(3), Int(4)).Rotate(Deg90), v(-Int(4), Int(3))},
		{"rotate half turn", v(Int(3), Int(4)).Rotate(Deg180), v(-Int(3), -Int(4))},
		{"len 3 4 5", v(Int(5), 0), v(v(Int(3), Int(4)).Len(), 0)},
		{"len of one unit", v(1, 0), v(v(0, -1).Len(), 0)},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, tt.got, tt.want)
		}
	}

	// Polar and Angle invert each other, and rotation turns by its angle and keeps the length.
	qs := raws(6, 2000)
	for i, a := range qs {
		ang := Angle(a)
		r := Q(uint32(qs[(i+1)%len(qs)])%uint32(Int(1000))) + One // In [1, 1001).
		p := Polar(ang, r)
		if d := int16(p.Angle() - ang); d > 1 || d < -1 {
			t.Fatalf("Polar(%d, %v).Angle() = %d", ang, r, p.Angle())
		}
		rot := Angle(i * 997)
		q := p.Rotate(rot)
		if d := int16(q.Angle() - p.Angle() - rot); d > 1 || d < -1 {
			t.Fatalf("%v rotated by %d has angle %d, want %d", p, rot, q.Angle(), p.Angle()+rot)
		}
		// Sin and Cos are within one unit, so the length may change by √2 units per unit of length.
		tol := 2 + 2*Q(p.Len().Floor())
		if d := q.Len() - p.Len(); d > tol || d < -tol {
			t.Fatalf("%v rotated by %d has length %v, want %v", p, rot, q.Len(), p.Len())
		}
	}
}
