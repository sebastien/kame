package core

// PackedList stores one scalar column until a different kind arrives.
// Only the builder may append; published lists are immutable.
type PackedList struct {
	text   []string
	ints   []int64
	floats []float64
	bools  []bool
	mixed  []scalar
}

type scalar struct {
	kind Kind
	b    bool
	i    int64
	f    float64
	text string
}

func (p *PackedList) Len() int {
	return len(p.text) + len(p.ints) + len(p.floats) + len(p.bools) + len(p.mixed)
}

func (p *PackedList) At(i int) Value {
	switch {
	case p.text != nil:
		return Value{Kind: String, Text: p.text[i]}
	case p.ints != nil:
		return Value{Kind: Int, Int: p.ints[i]}
	case p.floats != nil:
		return Value{Kind: Float, Float: p.floats[i]}
	case p.bools != nil:
		return Value{Kind: Bool, Bool: p.bools[i]}
	default:
		s := p.mixed[i]
		return Value{Kind: s.kind, Bool: s.b, Int: s.i, Float: s.f, Text: s.text}
	}
}

func (p *PackedList) Values(capacity int) []Value {
	n := p.Len()
	values := make([]Value, n, max(n, capacity))
	for i := range values {
		values[i] = p.At(i)
	}
	return values
}

func asScalar(v Value) scalar {
	return scalar{v.Kind, v.Bool, v.Int, v.Float, v.Text}
}

// Append rejects values requiring metadata or per-element ownership.
func (p *PackedList) Append(v Value, capacity int) bool {
	if v.Handle != nil || v.Kind < Nil || v.Kind > String {
		return false
	}
	n := p.Len()
	if n == 0 {
		switch v.Kind {
		case String:
			p.text = make([]string, 0, capacity)
		case Int:
			p.ints = make([]int64, 0, capacity)
		case Float:
			p.floats = make([]float64, 0, capacity)
		case Bool:
			p.bools = make([]bool, 0, capacity)
		}
	}
	switch {
	case p.text != nil && v.Kind == String:
		p.text = append(p.text, v.Text)
	case p.ints != nil && v.Kind == Int:
		p.ints = append(p.ints, v.Int)
	case p.floats != nil && v.Kind == Float:
		p.floats = append(p.floats, v.Float)
	case p.bools != nil && v.Kind == Bool:
		p.bools = append(p.bools, v.Bool)
	default:
		if p.mixed == nil {
			items := make([]scalar, n, max(n+1, capacity))
			for i := range items {
				items[i] = asScalar(p.At(i))
			}
			*p = PackedList{mixed: items}
		}
		p.mixed = append(p.mixed, asScalar(v))
	}
	return true
}
