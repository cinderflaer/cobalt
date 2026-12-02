// Package css implements Cobalt's from-scratch CSS parser, hash-indexed rule
// matcher, cascade and computed-style engine.
package css

// Declaration is a single property: value pair.
type Declaration struct {
	Prop      string // lowercased (custom properties keep their case)
	Value     string
	Important bool
}

// Specificity is (IDs, Classes+Attrs+Pseudo-classes, Tags).
type Specificity struct {
	A, B, C int
}

// Packed returns a 24-bit comparable representation.
func (s Specificity) Packed() uint32 {
	cl := func(v int) uint32 {
		if v > 255 {
			return 255
		}
		return uint32(v)
	}
	return cl(s.A)<<16 | cl(s.B)<<8 | cl(s.C)
}

func (s Specificity) add(o Specificity) Specificity {
	return Specificity{s.A + o.A, s.B + o.B, s.C + o.C}
}

func (s Specificity) max(o Specificity) Specificity {
	if o.Packed() > s.Packed() {
		return o
	}
	return s
}

// Selector is one complex selector (no top-level commas).
type Selector struct {
	Text  string
	Spec  Specificity
	comps []compound
	combs []byte // combs[i] joins comps[i] and comps[i+1]
}

// Rule is a style rule: one or more selectors sharing a declaration block.
type Rule struct {
	Selectors []Selector
	Decls     []Declaration
	Order     int // source order within the stylesheet
}

// MediaBlock is an @media block with its nested rules.
type MediaBlock struct {
	Query    string
	Queries  []MediaQuery
	Rules    []*Rule
	Children []*MediaBlock
	Order    int
}

// Stylesheet is a parsed stylesheet.
type Stylesheet struct {
	Rules []*Rule
	Media []*MediaBlock
	Count int // total order counter used
}
