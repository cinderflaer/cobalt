package css

import (
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

type Display uint8

const (
	DisplayBlock Display = iota
	DisplayInline
	DisplayInlineBlock
	DisplayFlex
	DisplayInlineFlex
	DisplayNone
	DisplayListItem
	DisplayTable
	DisplayTableRow
	DisplayTableCell
	DisplayTableRowGroup
	DisplayGrid
	DisplayInlineGrid
)

type Position uint8

const (
	PositionStatic Position = iota
	PositionRelative
	PositionAbsolute
	PositionFixed
	PositionSticky
)

type BoxSizing uint8

const (
	BoxSizingContentBox BoxSizing = iota
	BoxSizingBorderBox
)

type Visibility uint8

const (
	VisibilityVisible Visibility = iota
	VisibilityHidden
)

type Overflow uint8

const (
	OverflowVisible Overflow = iota
	OverflowHidden
	OverflowScroll
	OverflowAuto
)

type WhiteSpace uint8

const (
	WhiteSpaceNormal WhiteSpace = iota
	WhiteSpaceNowrap
	WhiteSpacePre
	WhiteSpacePreWrap
)

type FlexDirection uint8

const (
	FlexRow FlexDirection = iota
	FlexColumn
	FlexRowReverse
	FlexColumnReverse
)

type FlexWrap uint8

const (
	FlexNoWrap FlexWrap = iota
	FlexWrapOn
)

type JustifyContent uint8

const (
	JustifyStart JustifyContent = iota
	JustifyCenter
	JustifyEnd
	JustifySpaceBetween
	JustifySpaceAround
	JustifySpaceEvenly
)

type AlignItems uint8

const (
	AlignStretch AlignItems = iota
	AlignStart
	AlignCenter
	AlignEnd
	AlignBaseline
	AlignAuto // only meaningful for AlignSelf
)

type ListStyleType uint8

const (
	ListStyleNone ListStyleType = iota
	ListStyleDisc
	ListStyleCircle
	ListStyleSquare
	ListStyleDecimal
)

var listTypes = map[string]ListStyleType{
	"none": ListStyleNone, "disc": ListStyleDisc, "circle": ListStyleCircle, "square": ListStyleSquare,
	"decimal": ListStyleDecimal, "decimal-leading-zero": ListStyleDecimal, "lower-alpha": ListStyleDecimal,
	"upper-alpha": ListStyleDecimal, "lower-roman": ListStyleDecimal, "upper-roman": ListStyleDecimal,
	"lower-latin": ListStyleDecimal, "upper-latin": ListStyleDecimal, "lower-greek": ListStyleDecimal,
}

// ComputedStyle holds the resolved style of one node.
type ComputedStyle struct {
	Display    Display
	Position   Position
	BoxSizing  BoxSizing
	Visibility Visibility
	OverflowX  Overflow
	OverflowY  Overflow
	WhiteSpace WhiteSpace

	Color              types.Color
	BackgroundColor    types.Color
	HasBackground      bool
	BackgroundExplicit bool
	BorderExplicit     bool
	Opacity            float32

	FontFamily        string
	FontSize          float32
	FontWeight        int
	FontItalic        bool
	Monospace         bool
	LineHeight        float32 // px
	TextAlign         types.TextAlign
	TextUnderline     bool
	TextStrikethrough bool

	Width, Height, MinWidth, MaxWidth, MinHeight, MaxHeight Length

	MarginTop, MarginRight, MarginBottom, MarginLeft     Length
	PaddingTop, PaddingRight, PaddingBottom, PaddingLeft Length

	BorderTopWidth, BorderRightWidth, BorderBottomWidth, BorderLeftWidth float32
	BorderTopColor, BorderRightColor, BorderBottomColor, BorderLeftColor types.Color
	BorderRadius                                                         float32
	Top, Right, Bottom, Left                                             Length
	ZIndex                                                               int
	FlexDirection                                                        FlexDirection
	FlexWrap                                                             FlexWrap
	JustifyContent                                                       JustifyContent
	AlignItems                                                           AlignItems
	AlignSelf                                                            AlignItems
	RowGap, ColumnGap, FlexGrow, FlexShrink                              float32
	FlexBasis                                                            Length
	ListStyleType                                                        ListStyleType

	BackgroundImage    string
	BackgroundGradient *LinearGradient
	BackgroundSize     BackgroundSize
	BackgroundRepeat   BackgroundRepeat
	BackgroundPosX     float32
	BackgroundPosY     float32

	BoxShadows []BoxShadow

	GridTemplateColumns GridTemplate
	GridTemplateRows    GridTemplate
	GridColumn          GridSpan
	GridRow             GridSpan

	Float        Float
	Clear        Clear
	ObjectFit    ObjectFit
	TextOverflow TextOverflow
	LineClamp    int // >0 when -webkit-line-clamp or line-clamp is active

	Fill          types.Color
	FillSet       bool
	FillNone      bool
	FillCurrent   bool
	Stroke        types.Color
	StrokeSet     bool
	StrokeNone    bool
	StrokeCurrent bool

	// internal cascade state
	lhFactor, lhAbs float32
	bRaw            [4]float32
	bVis            [4]bool
	bCol            [4]types.Color
	bColSet         [4]bool
}

var defaultStyle = ComputedStyle{
	Display: DisplayInline, Opacity: 1, Color: types.Color{A: 255}, FontSize: 16, FontWeight: 400,
	TextAlign: types.TextAlignLeft, MinWidth: px(0), MinHeight: px(0),
	MaxWidth: Length{Unit: UnitNone}, MaxHeight: Length{Unit: UnitNone},
	MarginTop: px(0), MarginRight: px(0), MarginBottom: px(0), MarginLeft: px(0),
	PaddingTop: px(0), PaddingRight: px(0), PaddingBottom: px(0), PaddingLeft: px(0),
	AlignSelf: AlignAuto, FlexShrink: 1, ListStyleType: ListStyleDisc, lhFactor: 1.2,
	bRaw: [4]float32{3, 3, 3, 3}, LineHeight: 19.2,
}

// StyleTree holds computed styles indexed by NodeID.
type StyleTree struct {
	Styles []ComputedStyle
}

// Style returns the computed style of id (nil if out of range).
func (t *StyleTree) Style(id dom.NodeID) *ComputedStyle {
	if id < 0 || int(id) >= len(t.Styles) {
		return nil
	}
	return &t.Styles[id]
}

type varScope struct {
	parent *varScope
	m      map[string]string
}

func (s *varScope) get(name string) (string, bool) {
	for ; s != nil; s = s.parent {
		if v, ok := s.m[name]; ok {
			return v, true
		}
	}
	return "", false
}

type entry struct {
	key uint64
	d   *Declaration
}

type computer struct {
	doc      *dom.Document
	ua, auth *RuleIndex
	vw, vh   float32
	rootFS   float32
	tree     *StyleTree
	matched  []*indexedRule
	entries  []entry
	exp      []Declaration
	pres     [8]Declaration
}

// ComputeStyles runs the cascade over the whole document.
func ComputeStyles(doc *dom.Document, authorSheets []*Stylesheet, viewportWidth, viewportHeight float32, darkMode bool) *StyleTree {
	c := &computer{doc: doc, ua: defaultUAIndex(), vw: viewportWidth, vh: viewportHeight, rootFS: 16}
	c.auth = NewRuleIndex(viewportWidth, viewportHeight, darkMode)
	for _, sh := range authorSheets {
		c.auth.AddSheet(sh, false)
	}
	c.tree = &StyleTree{Styles: make([]ComputedStyle, len(doc.Nodes))}
	for i := range c.tree.Styles {
		c.tree.Styles[i].Display = DisplayNone
	}
	if len(doc.Nodes) == 0 {
		return c.tree
	}
	c.walk(doc.Root, &defaultStyle, nil)
	return c.tree
}

func (c *computer) walk(id dom.NodeID, parent *ComputedStyle, vars *varScope) {
	n := &c.doc.Nodes[id]
	if n.Removed {
		return
	}
	st := &c.tree.Styles[id]
	switch n.Type {
	case dom.DocumentNode:
		*st = defaultStyle
		st.Display = DisplayBlock
	case dom.TextNode:
		*st = *parent
		st.Display = DisplayInline
		return
	case dom.ElementNode:
		vars = c.computeElement(id, n, parent, vars, st)
		if st.Display == DisplayNone {
			c.markNone(id)
			return
		}
	default:
		return
	}
	for ch := n.FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		c.walk(ch, st, vars)
	}
}

func (c *computer) markNone(id dom.NodeID) {
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		c.tree.Styles[ch].Display = DisplayNone
		c.markNone(ch)
	}
}

func levelKey(level uint64, spec uint32, order int) uint64 {
	return level<<56 | uint64(spec)<<32 | uint64(uint32(order))
}

func (c *computer) computeElement(id dom.NodeID, n *dom.Node, parent *ComputedStyle, pvars *varScope, out *ComputedStyle) *varScope {
	cs := &c.tree.Styles[id]
	*cs = defaultStyle
	// inherited
	cs.Visibility, cs.WhiteSpace, cs.Color = parent.Visibility, parent.WhiteSpace, parent.Color
	cs.FontFamily, cs.FontSize, cs.FontWeight = parent.FontFamily, parent.FontSize, parent.FontWeight
	cs.FontItalic, cs.Monospace = parent.FontItalic, parent.Monospace
	cs.lhFactor, cs.lhAbs = parent.lhFactor, parent.lhAbs
	cs.TextAlign, cs.TextUnderline, cs.TextStrikethrough = parent.TextAlign, parent.TextUnderline, parent.TextStrikethrough
	cs.ListStyleType = parent.ListStyleType
	cs.Fill, cs.FillSet, cs.FillNone, cs.FillCurrent = parent.Fill, parent.FillSet, parent.FillNone, parent.FillCurrent
	cs.Stroke, cs.StrokeSet, cs.StrokeNone, cs.StrokeCurrent = parent.Stroke, parent.StrokeSet, parent.StrokeNone, parent.StrokeCurrent

	c.matched = c.ua.collect(c.doc, id, c.matched[:0])
	c.matched = c.auth.collect(c.doc, id, c.matched)
	es := c.entries[:0]
	for _, ir := range c.matched {
		spec := ir.sel.Spec.Packed()
		for i := range ir.decls {
			d := &ir.decls[i]
			var lvl uint64 = 1
			if ir.ua {
				lvl = 0
				if d.Important {
					lvl = 5
				}
			} else if d.Important {
				lvl = 3
			}
			o := ir.order<<12 | min(i, 4095)
			es = append(es, entry{levelKey(lvl, spec, o), d})
		}
	}
	if len(n.Attrs) > 0 {
		es = c.presentational(n, es)
		for i := range n.Attrs {
			if n.Attrs[i].Name == "style" {
				inl := ParseInlineStyle(n.Attrs[i].Value)
				for j := range inl {
					lvl := uint64(2)
					if inl[j].Important {
						lvl = 4
					}
					es = append(es, entry{levelKey(lvl, 0, j), &inl[j]})
				}
			}
		}
	}
	// insertion sort (stable)
	for i := 1; i < len(es); i++ {
		e := es[i]
		j := i - 1
		for j >= 0 && es[j].key > e.key {
			es[j+1] = es[j]
			j--
		}
		es[j+1] = e
	}
	c.entries = es

	scope := pvars
	for _, e := range es {
		if strings.HasPrefix(e.d.Prop, "--") {
			if scope == pvars {
				scope = &varScope{parent: pvars, m: make(map[string]string, 4)}
			}
			scope.m[e.d.Prop] = e.d.Value
		}
	}
	exp := c.exp[:0]
	for _, e := range es {
		d := e.d
		if strings.HasPrefix(d.Prop, "--") {
			continue
		}
		v := d.Value
		if strings.Contains(v, "var(") {
			r, ok := ResolveVars(v, scope.get)
			if !ok {
				continue
			}
			v = r
		}
		exp = expandInto(exp, d.Prop, v, d.Important)
	}
	c.exp = exp
	for i := range exp {
		if p := exp[i].Prop; p == "font-size" || p == "color" {
			c.apply(cs, parent, p, exp[i].Value)
		}
	}
	for i := range exp {
		if p := exp[i].Prop; p != "font-size" && p != "color" {
			c.apply(cs, parent, p, exp[i].Value)
		}
	}
	c.finish(cs)
	if n.Tag == dom.TagHTML {
		c.rootFS = cs.FontSize
	}
	return scope
}

func (c *computer) presentational(n *dom.Node, es []entry) []entry {
	k := 0
	add := func(p, v string) {
		if k < len(c.pres) {
			c.pres[k] = Declaration{Prop: p, Value: v}
			es = append(es, entry{levelKey(1, 0, 0), &c.pres[k]})
			k++
		}
	}
	dim := func(v string) string {
		v = strings.TrimSpace(v)
		if v != "" && v[len(v)-1] >= '0' && v[len(v)-1] <= '9' {
			if _, ok := ParseNumber(v); ok {
				return v + "px"
			}
		}
		return v
	}
	for i := range n.Attrs {
		a := &n.Attrs[i]
		switch a.Name {
		case "width":
			if n.Tag == dom.TagImg || n.Tag == dom.TagTable || n.Tag == dom.TagTd || n.Tag == dom.TagTh {
				add("width", dim(a.Value))
			}
		case "height":
			if n.Tag == dom.TagImg || n.Tag == dom.TagTable || n.Tag == dom.TagTd || n.Tag == dom.TagTh {
				add("height", dim(a.Value))
			}
		case "bgcolor":
			add("background-color", a.Value)
		case "text":
			if n.Tag == dom.TagBody {
				add("color", a.Value)
			}
		case "color":
			if n.CustomTag == "font" {
				add("color", a.Value)
			}
		case "align":
			switch strings.ToLower(a.Value) {
			case "center":
				if n.Tag == dom.TagTable {
					add("margin-left", "auto")
					add("margin-right", "auto")
				} else {
					add("text-align", "center")
				}
			case "right":
				if n.Tag != dom.TagTable && n.Tag != dom.TagImg {
					add("text-align", "right")
				}
			case "left":
				add("text-align", "left")
			}
		}
	}
	return es
}

func (c *computer) finish(cs *ComputedStyle) {
	for i := 0; i < 4; i++ {
		w := float32(0)
		if cs.bVis[i] {
			w = cs.bRaw[i]
		}
		col := cs.Color
		if cs.bColSet[i] {
			col = cs.bCol[i]
		}
		switch i {
		case 0:
			cs.BorderTopWidth, cs.BorderTopColor = w, col
		case 1:
			cs.BorderRightWidth, cs.BorderRightColor = w, col
		case 2:
			cs.BorderBottomWidth, cs.BorderBottomColor = w, col
		case 3:
			cs.BorderLeftWidth, cs.BorderLeftColor = w, col
		}
	}
	if cs.lhAbs > 0 {
		cs.LineHeight = cs.lhAbs
	} else {
		cs.LineHeight = cs.lhFactor * cs.FontSize
	}
	if cs.FillCurrent {
		cs.Fill = cs.Color
	}
	if cs.StrokeCurrent {
		cs.Stroke = cs.Color
	}
	cs.HasBackground = cs.BackgroundColor.A > 0 || cs.BackgroundImage != "" || cs.BackgroundGradient != nil
	if cs.Position == PositionAbsolute || cs.Position == PositionFixed {
		cs.Float = FloatNone
		blockify(cs)
	} else if cs.Float != FloatNone {
		blockify(cs)
	}
}

func blockify(cs *ComputedStyle) {
	switch cs.Display {
	case DisplayInline, DisplayInlineBlock:
		cs.Display = DisplayBlock
	case DisplayInlineFlex:
		cs.Display = DisplayFlex
	case DisplayInlineGrid:
		cs.Display = DisplayGrid
	}
}

// ---- property application ----

func (c *computer) lenPx(l Length, fs float32) float32 {
	return l.Resolve(0, fs, c.rootFS, c.vw, c.vh)
}

func isInheritedProp(p string) bool {
	switch p {
	case "color", "font-family", "font-size", "font-weight", "font-style", "line-height", "text-align",
		"white-space", "visibility", "list-style-type", "text-decoration-line", "fill", "stroke":
		return true
	}
	return false
}

func copyProp(dst, src *ComputedStyle, p string) {
	switch p {
	case "display":
		dst.Display = src.Display
	case "position":
		dst.Position = src.Position
	case "box-sizing":
		dst.BoxSizing = src.BoxSizing
	case "visibility":
		dst.Visibility = src.Visibility
	case "overflow-x":
		dst.OverflowX = src.OverflowX
	case "overflow-y":
		dst.OverflowY = src.OverflowY
	case "white-space":
		dst.WhiteSpace = src.WhiteSpace
	case "color":
		dst.Color = src.Color
	case "background-color":
		dst.BackgroundColor = src.BackgroundColor
		dst.BackgroundExplicit = src.BackgroundExplicit
	case "opacity":
		dst.Opacity = src.Opacity
	case "font-family":
		dst.FontFamily, dst.Monospace = src.FontFamily, src.Monospace
	case "font-size":
		dst.FontSize = src.FontSize
	case "font-weight":
		dst.FontWeight = src.FontWeight
	case "font-style":
		dst.FontItalic = src.FontItalic
	case "line-height":
		dst.lhFactor, dst.lhAbs = src.lhFactor, src.lhAbs
	case "text-align":
		dst.TextAlign = src.TextAlign
	case "text-decoration-line":
		dst.TextUnderline, dst.TextStrikethrough = src.TextUnderline, src.TextStrikethrough
	case "width":
		dst.Width = src.Width
	case "height":
		dst.Height = src.Height
	case "min-width":
		dst.MinWidth = src.MinWidth
	case "max-width":
		dst.MaxWidth = src.MaxWidth
	case "min-height":
		dst.MinHeight = src.MinHeight
	case "max-height":
		dst.MaxHeight = src.MaxHeight
	case "margin-top":
		dst.MarginTop = src.MarginTop
	case "margin-right":
		dst.MarginRight = src.MarginRight
	case "margin-bottom":
		dst.MarginBottom = src.MarginBottom
	case "margin-left":
		dst.MarginLeft = src.MarginLeft
	case "padding-top":
		dst.PaddingTop = src.PaddingTop
	case "padding-right":
		dst.PaddingRight = src.PaddingRight
	case "padding-bottom":
		dst.PaddingBottom = src.PaddingBottom
	case "padding-left":
		dst.PaddingLeft = src.PaddingLeft
	case "top":
		dst.Top = src.Top
	case "right":
		dst.Right = src.Right
	case "bottom":
		dst.Bottom = src.Bottom
	case "left":
		dst.Left = src.Left
	case "z-index":
		dst.ZIndex = src.ZIndex
	case "border-radius":
		dst.BorderRadius = src.BorderRadius
	case "list-style-type":
		dst.ListStyleType = src.ListStyleType
	case "flex-direction":
		dst.FlexDirection = src.FlexDirection
	case "flex-wrap":
		dst.FlexWrap = src.FlexWrap
	case "justify-content":
		dst.JustifyContent = src.JustifyContent
	case "align-items":
		dst.AlignItems = src.AlignItems
	case "align-self":
		dst.AlignSelf = src.AlignSelf
	case "row-gap":
		dst.RowGap = src.RowGap
	case "column-gap":
		dst.ColumnGap = src.ColumnGap
	case "flex-grow":
		dst.FlexGrow = src.FlexGrow
	case "flex-shrink":
		dst.FlexShrink = src.FlexShrink
	case "flex-basis":
		dst.FlexBasis = src.FlexBasis
	case "background-image":
		dst.BackgroundImage, dst.BackgroundGradient = src.BackgroundImage, src.BackgroundGradient
	case "background-size":
		dst.BackgroundSize = src.BackgroundSize
	case "background-repeat":
		dst.BackgroundRepeat = src.BackgroundRepeat
	case "background-position":
		dst.BackgroundPosX, dst.BackgroundPosY = src.BackgroundPosX, src.BackgroundPosY
	case "box-shadow":
		dst.BoxShadows = src.BoxShadows
	case "grid-template-columns":
		dst.GridTemplateColumns = src.GridTemplateColumns
	case "grid-template-rows":
		dst.GridTemplateRows = src.GridTemplateRows
	case "grid-column":
		dst.GridColumn = src.GridColumn
	case "grid-row":
		dst.GridRow = src.GridRow
	case "grid-column-start":
		dst.GridColumn.Start = src.GridColumn.Start
	case "grid-column-end":
		dst.GridColumn.End = src.GridColumn.End
	case "grid-row-start":
		dst.GridRow.Start = src.GridRow.Start
	case "grid-row-end":
		dst.GridRow.End = src.GridRow.End
	case "float":
		dst.Float = src.Float
	case "clear":
		dst.Clear = src.Clear
	case "object-fit":
		dst.ObjectFit = src.ObjectFit
	case "text-overflow":
		dst.TextOverflow = src.TextOverflow
	case "-webkit-line-clamp", "line-clamp":
		dst.LineClamp = src.LineClamp
	case "fill":
		dst.Fill, dst.FillSet, dst.FillNone, dst.FillCurrent = src.Fill, src.FillSet, src.FillNone, src.FillCurrent
	case "stroke":
		dst.Stroke, dst.StrokeSet, dst.StrokeNone, dst.StrokeCurrent = src.Stroke, src.StrokeSet, src.StrokeNone, src.StrokeCurrent
	default:
		if rest, ok := strings.CutPrefix(p, "border-"); ok {
			side, kind, _ := strings.Cut(rest, "-")
			for i, s := range sides {
				if s != side {
					continue
				}
				switch kind {
				case "width":
					dst.bRaw[i] = src.bRaw[i]
				case "style":
					dst.bVis[i] = src.bVis[i]
				case "color":
					dst.bCol[i], dst.bColSet[i] = src.bCol[i], src.bColSet[i]
					if !src.bColSet[i] {
						dst.bCol[i], dst.bColSet[i] = src.Color, true
					}
				}
			}
		}
	}
}

func (c *computer) colorVal(cs *ComputedStyle, v string) (types.Color, bool) {
	if IsCurrentColor(v) {
		return cs.Color, true
	}
	return ParseColor(v)
}

func (c *computer) apply(cs, parent *ComputedStyle, prop, val string) {
	v := strings.TrimSpace(val)
	switch prop {
	case "grid-row-gap":
		prop = "row-gap"
	case "grid-column-gap":
		prop = "column-gap"
	}
	var lv string
	if prop == "font-family" {
		lv = v
	} else {
		lv = strings.ToLower(v)
	}
	if prop != "font-family" && cssWide[lv] || prop == "font-family" && cssWide[strings.ToLower(v)] {
		switch strings.ToLower(v) {
		case "inherit":
			copyProp(cs, parent, prop)
		case "initial":
			copyProp(cs, &defaultStyle, prop)
		default:
			if isInheritedProp(prop) {
				copyProp(cs, parent, prop)
			} else {
				copyProp(cs, &defaultStyle, prop)
			}
		}
		return
	}
	setLen := func(dst *Length, allowAuto, allowNone bool) {
		l, ok := ParseLength(v)
		if !ok {
			return
		}
		if l.Unit == UnitAuto && !allowAuto || l.Unit == UnitNone && !allowNone {
			return
		}
		*dst = l
	}
	switch prop {
	case "display":
		switch lv {
		case "block", "flow-root", "table-caption", "-webkit-box", "-moz-box":
			cs.Display = DisplayBlock
		case "grid":
			cs.Display = DisplayGrid
		case "inline-grid":
			cs.Display = DisplayInlineGrid
		case "inline", "contents":
			cs.Display = DisplayInline
		case "inline-block":
			cs.Display = DisplayInlineBlock
		case "flex":
			cs.Display = DisplayFlex
		case "inline-flex":
			cs.Display = DisplayInlineFlex
		case "none":
			cs.Display = DisplayNone
		case "list-item":
			cs.Display = DisplayListItem
		case "table", "inline-table":
			cs.Display = DisplayTable
		case "table-row":
			cs.Display = DisplayTableRow
		case "table-cell":
			cs.Display = DisplayTableCell
		case "table-row-group", "table-header-group", "table-footer-group":
			cs.Display = DisplayTableRowGroup
		}
	case "position":
		switch lv {
		case "static":
			cs.Position = PositionStatic
		case "relative":
			cs.Position = PositionRelative
		case "absolute":
			cs.Position = PositionAbsolute
		case "fixed":
			cs.Position = PositionFixed
		case "sticky", "-webkit-sticky":
			cs.Position = PositionSticky
		}
	case "box-sizing":
		if lv == "border-box" {
			cs.BoxSizing = BoxSizingBorderBox
		} else if lv == "content-box" {
			cs.BoxSizing = BoxSizingContentBox
		}
	case "visibility":
		switch lv {
		case "visible":
			cs.Visibility = VisibilityVisible
		case "hidden", "collapse":
			cs.Visibility = VisibilityHidden
		}
	case "overflow-x", "overflow-y":
		var o Overflow
		switch lv {
		case "visible":
			o = OverflowVisible
		case "hidden", "clip":
			o = OverflowHidden
		case "scroll":
			o = OverflowScroll
		case "auto":
			o = OverflowAuto
		default:
			return
		}
		if prop == "overflow-x" {
			cs.OverflowX = o
		} else {
			cs.OverflowY = o
		}
	case "white-space":
		switch lv {
		case "normal", "break-spaces":
			cs.WhiteSpace = WhiteSpaceNormal
			if lv == "break-spaces" {
				cs.WhiteSpace = WhiteSpacePreWrap
			}
		case "nowrap":
			cs.WhiteSpace = WhiteSpaceNowrap
		case "pre":
			cs.WhiteSpace = WhiteSpacePre
		case "pre-wrap", "pre-line":
			cs.WhiteSpace = WhiteSpacePreWrap
		}
	case "color":
		if IsCurrentColor(v) {
			cs.Color = parent.Color
		} else if col, ok := ParseColor(v); ok {
			cs.Color = col
		}
	case "fill":
		if lv == "none" {
			cs.Fill, cs.FillSet, cs.FillNone, cs.FillCurrent = types.Color{}, false, true, false
		} else if IsCurrentColor(v) {
			cs.Fill, cs.FillSet, cs.FillNone, cs.FillCurrent = cs.Color, true, false, true
		} else if col, ok := ParseColor(v); ok {
			cs.Fill, cs.FillSet, cs.FillNone, cs.FillCurrent = col, true, false, false
		}
	case "stroke":
		if lv == "none" {
			cs.Stroke, cs.StrokeSet, cs.StrokeNone, cs.StrokeCurrent = types.Color{}, false, true, false
		} else if IsCurrentColor(v) {
			cs.Stroke, cs.StrokeSet, cs.StrokeNone, cs.StrokeCurrent = cs.Color, true, false, true
		} else if col, ok := ParseColor(v); ok {
			cs.Stroke, cs.StrokeSet, cs.StrokeNone, cs.StrokeCurrent = col, true, false, false
		}
	case "-webkit-line-clamp", "line-clamp":
		if lv == "none" {
			cs.LineClamp = 0
		} else if n, err := strconv.Atoi(lv); err == nil && n > 0 {
			cs.LineClamp = n
		}
	case "background-color":
		if col, ok := c.colorVal(cs, v); ok {
			cs.BackgroundColor = col
			cs.BackgroundExplicit = true
		}
	case "background-image", "background-size", "background-repeat", "background-position", "box-shadow",
		"grid-template-columns", "grid-template-rows", "grid-column", "grid-row", "grid-column-start",
		"grid-column-end", "grid-row-start", "grid-row-end", "float", "clear", "object-fit", "text-overflow":
		c.applyModern(cs, prop, v, lv)
	case "opacity":
		if n, ok := ParseNumber(strings.TrimSuffix(v, "%")); ok {
			if strings.HasSuffix(v, "%") {
				n /= 100
			}
			cs.Opacity = max(0, min(1, n))
		}
	case "font-family":
		c.setFontFamily(cs, v)
	case "font-size":
		c.setFontSize(cs, parent, lv)
	case "font-weight":
		switch lv {
		case "normal":
			cs.FontWeight = 400
		case "bold":
			cs.FontWeight = 700
		case "bolder":
			switch w := parent.FontWeight; {
			case w < 400:
				cs.FontWeight = 400
			case w < 600:
				cs.FontWeight = 700
			default:
				cs.FontWeight = 900
			}
		case "lighter":
			switch w := parent.FontWeight; {
			case w > 750:
				cs.FontWeight = 700
			case w > 550:
				cs.FontWeight = 400
			default:
				cs.FontWeight = 100
			}
		default:
			if n, ok := ParseNumber(lv); ok && n >= 1 && n <= 1000 {
				cs.FontWeight = int(n)
			}
		}
	case "font-style":
		cs.FontItalic = lv == "italic" || strings.HasPrefix(lv, "oblique")
	case "line-height":
		c.setLineHeight(cs, lv)
	case "text-align":
		switch lv {
		case "center", "-webkit-center", "-moz-center":
			cs.TextAlign = types.TextAlignCenter
		case "right", "end":
			cs.TextAlign = types.TextAlignRight
		case "left", "start", "justify":
			cs.TextAlign = types.TextAlignLeft
		}
	case "text-decoration-line":
		cs.TextUnderline = strings.Contains(lv, "underline")
		cs.TextStrikethrough = strings.Contains(lv, "line-through")
	case "width":
		setLen(&cs.Width, true, false)
	case "height":
		setLen(&cs.Height, true, false)
	case "min-width":
		setLen(&cs.MinWidth, true, false)
	case "min-height":
		setLen(&cs.MinHeight, true, false)
	case "max-width":
		setLen(&cs.MaxWidth, false, true)
	case "max-height":
		setLen(&cs.MaxHeight, false, true)
	case "margin-top":
		setLen(&cs.MarginTop, true, false)
	case "margin-right":
		setLen(&cs.MarginRight, true, false)
	case "margin-bottom":
		setLen(&cs.MarginBottom, true, false)
	case "margin-left":
		setLen(&cs.MarginLeft, true, false)
	case "padding-top":
		setLen(&cs.PaddingTop, false, false)
	case "padding-right":
		setLen(&cs.PaddingRight, false, false)
	case "padding-bottom":
		setLen(&cs.PaddingBottom, false, false)
	case "padding-left":
		setLen(&cs.PaddingLeft, false, false)
	case "top":
		setLen(&cs.Top, true, false)
	case "right":
		setLen(&cs.Right, true, false)
	case "bottom":
		setLen(&cs.Bottom, true, false)
	case "left":
		setLen(&cs.Left, true, false)
	case "z-index":
		if n, err := strconv.Atoi(lv); err == nil {
			cs.ZIndex = n
		} else if lv == "auto" {
			cs.ZIndex = 0
		}
	case "border-radius":
		if l, ok := ParseLength(v); ok && l.Unit != UnitAuto && l.Unit != UnitNone {
			if l.Unit == UnitPercent {
				if l.Value >= 50 {
					cs.BorderRadius = 9999
				} else {
					cs.BorderRadius = l.Value
				}
			} else {
				cs.BorderRadius = c.lenPx(l, cs.FontSize)
			}
		}
	case "list-style-type":
		if t, ok := listTypes[lv]; ok {
			cs.ListStyleType = t
		}
	case "flex-direction":
		switch lv {
		case "row":
			cs.FlexDirection = FlexRow
		case "column":
			cs.FlexDirection = FlexColumn
		case "row-reverse":
			cs.FlexDirection = FlexRowReverse
		case "column-reverse":
			cs.FlexDirection = FlexColumnReverse
		}
	case "flex-wrap":
		switch lv {
		case "nowrap":
			cs.FlexWrap = FlexNoWrap
		case "wrap", "wrap-reverse":
			cs.FlexWrap = FlexWrapOn
		}
	case "justify-content":
		switch lv {
		case "flex-start", "start", "left", "normal", "stretch":
			cs.JustifyContent = JustifyStart
		case "center":
			cs.JustifyContent = JustifyCenter
		case "flex-end", "end", "right":
			cs.JustifyContent = JustifyEnd
		case "space-between":
			cs.JustifyContent = JustifySpaceBetween
		case "space-around":
			cs.JustifyContent = JustifySpaceAround
		case "space-evenly":
			cs.JustifyContent = JustifySpaceEvenly
		}
	case "align-items", "align-self":
		var a AlignItems
		switch lv {
		case "stretch", "normal":
			a = AlignStretch
		case "flex-start", "start", "self-start":
			a = AlignStart
		case "center":
			a = AlignCenter
		case "flex-end", "end", "self-end":
			a = AlignEnd
		case "baseline":
			a = AlignBaseline
		case "auto":
			if prop == "align-self" {
				a = AlignAuto
			} else {
				a = AlignStretch
			}
		default:
			return
		}
		if prop == "align-items" {
			cs.AlignItems = a
		} else {
			cs.AlignSelf = a
		}
	case "row-gap", "column-gap":
		var g float32
		if l, ok := ParseLength(v); ok && l.Unit != UnitPercent && l.Unit != UnitAuto && l.Unit != UnitNone {
			g = c.lenPx(l, cs.FontSize)
		} else if lv != "normal" {
			return
		}
		if prop == "row-gap" {
			cs.RowGap = g
		} else {
			cs.ColumnGap = g
		}
	case "flex-grow", "flex-shrink":
		if n, ok := ParseNumber(lv); ok && n >= 0 {
			if prop == "flex-grow" {
				cs.FlexGrow = n
			} else {
				cs.FlexShrink = n
			}
		}
	case "flex-basis":
		if lv == "content" {
			cs.FlexBasis = Length{}
		} else {
			setLen(&cs.FlexBasis, true, false)
		}
	default:
		if rest, ok := strings.CutPrefix(prop, "border-"); ok {
			side, kind, _ := strings.Cut(rest, "-")
			for i, s := range sides {
				if s != side {
					continue
				}
				switch kind {
				case "width":
					switch lv {
					case "thin":
						cs.bRaw[i] = 1
						cs.BorderExplicit = true
					case "medium":
						cs.bRaw[i] = 3
						cs.BorderExplicit = true
					case "thick":
						cs.bRaw[i] = 5
						cs.BorderExplicit = true
					default:
						if l, ok := ParseLength(lv); ok && l.Unit != UnitAuto && l.Unit != UnitNone && l.Unit != UnitPercent {
							cs.bRaw[i] = max(0, c.lenPx(l, cs.FontSize))
							cs.BorderExplicit = true
						}
					}
				case "style":
					if isBorderStyle(lv) {
						cs.bVis[i] = lv != "none" && lv != "hidden"
						cs.BorderExplicit = true
					}
				case "color":
					if IsCurrentColor(v) {
						cs.bColSet[i] = false
					} else if col, ok := ParseColor(v); ok {
						cs.bCol[i], cs.bColSet[i] = col, true
					}
				}
			}
		}
	}
}

var monoFamilies = map[string]bool{"monospace": true, "courier": true, "courier new": true, "consolas": true,
	"menlo": true, "monaco": true, "ui-monospace": true, "sfmono-regular": true, "sf mono": true,
	"lucida console": true, "dejavu sans mono": true, "liberation mono": true, "fira code": true, "jetbrains mono": true}

var otherGenerics = map[string]bool{"sans-serif": true, "serif": true, "system-ui": true, "cursive": true, "fantasy": true}

func (c *computer) setFontFamily(cs *ComputedStyle, v string) {
	parts := splitTop(v, ',')
	names := make([]string, 0, len(parts))
	mono, decided := false, false
	for _, p := range parts {
		p = strings.Trim(strings.TrimSpace(p), `"'`)
		if p == "" {
			continue
		}
		names = append(names, p)
		lp := strings.ToLower(p)
		if !decided {
			if monoFamilies[lp] {
				mono, decided = true, true
			} else if otherGenerics[lp] {
				decided = true
			}
		}
	}
	if len(names) == 0 {
		return
	}
	cs.FontFamily = strings.Join(names, ", ")
	cs.Monospace = mono
}

func (c *computer) setFontSize(cs, parent *ComputedStyle, lv string) {
	var fs float32
	switch lv {
	case "xx-small":
		fs = 9
	case "x-small":
		fs = 10
	case "small":
		fs = 13
	case "medium":
		fs = 16
	case "large":
		fs = 18
	case "x-large":
		fs = 24
	case "xx-large":
		fs = 32
	case "smaller":
		fs = parent.FontSize / 1.2
	case "larger":
		fs = parent.FontSize * 1.2
	default:
		l, ok := ParseLength(lv)
		if !ok || l.Unit == UnitAuto || l.Unit == UnitNone {
			return
		}
		switch l.Unit {
		case UnitPercent:
			fs = parent.FontSize * l.Value / 100
		case UnitEm:
			fs = parent.FontSize * l.Value
		default:
			fs = l.Resolve(0, parent.FontSize, c.rootFS, c.vw, c.vh)
		}
	}
	if fs < 0 {
		return
	}
	cs.FontSize = fs
}

func (c *computer) setLineHeight(cs *ComputedStyle, lv string) {
	if lv == "normal" {
		cs.lhFactor, cs.lhAbs = 1.2, 0
		return
	}
	if n, ok := ParseNumber(lv); ok {
		if n >= 0 {
			cs.lhFactor, cs.lhAbs = n, 0
		}
		return
	}
	l, ok := ParseLength(lv)
	if !ok || l.Unit == UnitAuto || l.Unit == UnitNone {
		return
	}
	switch l.Unit {
	case UnitPercent:
		cs.lhFactor, cs.lhAbs = l.Value/100, 0
	case UnitEm:
		cs.lhFactor, cs.lhAbs = l.Value, 0
	default:
		cs.lhAbs = c.lenPx(l, cs.FontSize)
		if cs.lhAbs <= 0 {
			cs.lhAbs = 0
			cs.lhFactor = 0
		}
	}
}
