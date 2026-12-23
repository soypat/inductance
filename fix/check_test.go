//go:build fixcheck

package fix

import "testing"

// Run with: go test -tags fixcheck
func TestCheck(t *testing.T) {
	tests := []struct {
		name string
		op   func()
	}{
		{"Int above range", func() { Int(1 << 15) }},
		{"Int below range", func() { Int(-1<<15 - 1) }},
		{"Ratio overflow", func() { Ratio(1<<15, 1) }},
		{"Mul overflow", func() { Max.Mul(Int(2)) }},
		{"Mul negative overflow", func() { Min.Mul(-One) }},
		{"Div overflow", func() { One.Div(1) }},
		{"Abs of Min", func() { Min.Abs() }},
		{"Wide to Q overflow", func() { Max.MulWide(Max).Q() }},
		{"Sqrt of negative", func() { (-One).Sqrt() }},
		{"Vec2 Add overflow", func() { Vec2{Max, 0}.Add(Vec2{1, 0}) }},
		{"Vec2 Sub overflow", func() { Vec2{0, Min}.Sub(Vec2{0, 1}) }},
		{"Len overflow", func() { Vec2{Max, Max}.Len() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("did not panic")
				}
			}()
			tt.op()
		})
	}
}
