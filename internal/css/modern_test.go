package css

import (
	"testing"

	"github.com/cinderflaer/cobalt/internal/types"
)

// styleOf computes css for a single <div id=x> (plus optional parent style) and returns the div style.
func styleOf(t *testing.T, sheet string, attrs ...string) *ComputedStyle {
	t.Helper()
	d, _, b := page()
	id := el(d, b, "div", attrs...)
	tr := compute(d, sheet, 800, false)
	return tr.Style(id)
}

func inl(t *testing.T, style string) *ComputedStyle {
	t.Helper()
	return styleOf(t, "", "style", style)
}

func TestDisplayGrid(t *testing.T) {
	if s := inl(t, "display:grid"); s.Display != DisplayGrid {
		t.Fatalf("grid: %v", s.Display)
	}
	if s := inl(t, "display:inline-grid"); s.Display != DisplayInlineGrid {
		t.Fatalf("inline-grid: %v", s.Display)
	}
	if s := inl(t, "display:inline-grid;position:absolute"); s.Display != DisplayGrid {
		t.Fatalf("abs inline-grid: %v", s.Display)
	}
	if s := inl(t, "display:inline-grid;float:left"); s.Display != DisplayGrid {
		t.Fatalf("float inline-grid: %v", s.Display)
	}
}

func TestBackgroundImageURL(t *testing.T) {
	cases := map[string]string{
		`url(Foo/Bar.PNG)`:   "Foo/Bar.PNG",
		`url("Foo/Bar.PNG")`: "Foo/Bar.PNG",
		`URL('A.png')`:       "A.png",
		`url(data:image/svg+xml;base64,PHN2Zz5BQkM=)`:                                     "data:image/svg+xml;base64,PHN2Zz5BQkM=",
		`url("data:image/svg+xml;base64,PHN2Zz5BQkM=")`:                                   "data:image/svg+xml;base64,PHN2Zz5BQkM=",
		`url(data:image/png;base64,iVBORw0KGgoAAAANSUhEUg)`:                               "data:image/png;base64,iVBORw0KGgoAAAANSUhEUg",
		`url("data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg'><rect/></svg>")`: "data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg'><rect/></svg>",
	}
	for in, want := range cases {
		s := styleOf(t, "div{background-image:"+in+"}")
		if s.BackgroundImage != want || !s.HasBackground || s.BackgroundGradient != nil {
			t.Errorf("%s -> %q (has=%v)", in, s.BackgroundImage, s.HasBackground)
		}
		s = styleOf(t, "div{background:"+in+" no-repeat}")
		if s.BackgroundImage != want || s.BackgroundRepeat != BgNoRepeat {
			t.Errorf("shorthand %s -> %q rep=%v", in, s.BackgroundImage, s.BackgroundRepeat)
		}
	}
	s := styleOf(t, "div{background-image:url(a.png)} div{background-image:none}")
	if s.BackgroundImage != "" || s.HasBackground {
		t.Fatal("none should clear")
	}
	s = styleOf(t, "div{background-image:linear-gradient(red,blue)} div{background-image:none}")
	if s.BackgroundGradient != nil {
		t.Fatal("none should clear gradient")
	}
}

func TestGradientDirections(t *testing.T) {
	cases := map[string]float32{
		"red, blue":                  180,
		"to top, red, blue":          0,
		"to right, red, blue":        90,
		"to bottom, red, blue":       180,
		"to left, red, blue":         270,
		"to top right, red, blue":    45,
		"to right top, red, blue":    45,
		"to bottom right, red, blue": 135,
		"to right bottom, red, blue": 135,
		"to bottom left, red, blue":  225,
		"to left bottom, red, blue":  225,
		"to top left, red, blue":     315,
		"to left top, red, blue":     315,
		"45deg, red, blue":           45,
		"0.25turn, red, blue":        90,
		"200grad, red, blue":         180,
	}
	for in, want := range cases {
		s := styleOf(t, "div{background-image:linear-gradient("+in+")}")
		g := s.BackgroundGradient
		if g == nil || g.Angle != want {
			t.Errorf("%s: %+v want %v", in, g, want)
		}
	}
	s := styleOf(t, "div{background-image:linear-gradient(3.14159265rad, red, blue)}")
	if g := s.BackgroundGradient; g == nil || g.Angle < 179.9 || g.Angle > 180.1 {
		t.Errorf("rad: %+v", g)
	}
	if !s.HasBackground {
		t.Error("HasBackground")
	}
}

func TestGradientStops(t *testing.T) {
	s := styleOf(t, "div{background-image:linear-gradient(90deg, rgba(255, 0, 0, 0.5) 10%, #00f 60%, green)}")
	g := s.BackgroundGradient
	if g == nil || len(g.Stops) != 3 {
		t.Fatalf("%+v", g)
	}
	if g.Stops[0].Pos != 0.1 || g.Stops[0].Color != (types.Color{R: 255, A: 128}) {
		t.Errorf("stop0 %+v", g.Stops[0])
	}
	if g.Stops[1].Pos != 0.6 || g.Stops[1].Color != (types.Color{B: 255, A: 255}) {
		t.Errorf("stop1 %+v", g.Stops[1])
	}
	if g.Stops[2].Pos != 1 {
		t.Errorf("stop2 %+v", g.Stops[2])
	}
	// implicit distribution
	s = styleOf(t, "div{background-image:linear-gradient(red, yellow, lime, blue)}")
	g = s.BackgroundGradient
	if len(g.Stops) != 4 || g.Stops[0].Pos != 0 || g.Stops[3].Pos != 1 {
		t.Fatalf("%+v", g)
	}
	if d := g.Stops[1].Pos - 1.0/3; d > 0.001 || d < -0.001 {
		t.Errorf("mid %v", g.Stops[1].Pos)
	}
	// interpolation between explicit
	s = styleOf(t, "div{background-image:linear-gradient(red 0%, yellow, blue 100%)}")
	if p := s.BackgroundGradient.Stops[1].Pos; p != 0.5 {
		t.Errorf("mid %v", p)
	}
	// currentColor
	s = styleOf(t, "div{color:#0f0;background-image:linear-gradient(currentColor, transparent)}")
	if c := s.BackgroundGradient.Stops[0].Color; c != (types.Color{G: 255, A: 255}) {
		t.Errorf("currentColor %+v", c)
	}
	if s.BackgroundGradient.Stops[1].Color.A != 0 {
		t.Error("transparent")
	}
	// too few stops
	s = styleOf(t, "div{background-image:linear-gradient(red)}")
	if s.BackgroundGradient != nil {
		t.Error("single stop should be invalid")
	}
	s = styleOf(t, "div{background-image:linear-gradient(red, notacolor)}")
	if s.BackgroundGradient != nil {
		t.Error("invalid stop")
	}
}

func TestBackgroundLayers(t *testing.T) {
	s := styleOf(t, "div{background-image:linear-gradient(red, blue), url(Img.PNG)}")
	if s.BackgroundGradient == nil || s.BackgroundImage != "" {
		t.Errorf("first layer gradient: %+v %q", s.BackgroundGradient, s.BackgroundImage)
	}
	s = styleOf(t, "div{background-image:url(Img.PNG), linear-gradient(red, blue)}")
	if s.BackgroundImage != "Img.PNG" || s.BackgroundGradient != nil {
		t.Errorf("first layer url: %+v %q", s.BackgroundGradient, s.BackgroundImage)
	}
	s = styleOf(t, "div{background-image:radial-gradient(red, blue), url(B.png)}")
	if s.BackgroundImage != "B.png" {
		t.Errorf("skips unsupported layer: %q", s.BackgroundImage)
	}
}

func TestBackgroundLonghands(t *testing.T) {
	s := styleOf(t, "div{background-size:cover;background-repeat:repeat-x;background-position:right bottom}")
	if s.BackgroundSize.Kind != BgSizeCover || s.BackgroundSize.FitString() != "cover" {
		t.Error("cover")
	}
	if s.BackgroundRepeat != BgRepeatX || s.BackgroundRepeat.String() != "repeat-x" {
		t.Error("repeat-x")
	}
	if s.BackgroundPosX != 1 || s.BackgroundPosY != 1 {
		t.Errorf("pos %v %v", s.BackgroundPosX, s.BackgroundPosY)
	}
	s = styleOf(t, "div{background-size:contain}")
	if s.BackgroundSize.FitString() != "contain" {
		t.Error("contain")
	}
	s = styleOf(t, "div{background-size:50% 20px}")
	if s.BackgroundSize.Kind != BgSizeLength || s.BackgroundSize.Width != (Length{50, UnitPercent}) ||
		s.BackgroundSize.Height != px(20) || s.BackgroundSize.FitString() != "fill" {
		t.Errorf("%+v", s.BackgroundSize)
	}
	s = styleOf(t, "div{background-size:30px}")
	if s.BackgroundSize.Width != px(30) || !s.BackgroundSize.Height.IsAuto() {
		t.Errorf("%+v", s.BackgroundSize)
	}
	s = styleOf(t, "div{background-size:auto}")
	if s.BackgroundSize.Kind != BgSizeAuto || s.BackgroundSize.FitString() != "" {
		t.Error("auto")
	}
	for in, want := range map[string]BackgroundRepeat{"repeat": BgRepeat, "no-repeat": BgNoRepeat, "repeat-y": BgRepeatY} {
		if s = styleOf(t, "div{background-repeat:"+in+"}"); s.BackgroundRepeat != want || want.String() != in {
			t.Errorf("repeat %s", in)
		}
	}
	if BgRepeat.String() != "repeat" || BgNoRepeat.String() != "no-repeat" {
		t.Error("String")
	}
	type xy struct{ x, y float32 }
	for in, want := range map[string]xy{
		"center":        {0.5, 0.5},
		"left top":      {0, 0},
		"top":           {0.5, 0},
		"bottom":        {0.5, 1},
		"right":         {1, 0.5},
		"25% 75%":       {0.25, 0.75},
		"top left":      {0, 0},
		"bottom center": {0.5, 1},
		"center bottom": {0.5, 1},
	} {
		s = styleOf(t, "div{background-position:"+in+"}")
		if s.BackgroundPosX != want.x || s.BackgroundPosY != want.y {
			t.Errorf("pos %s: %v,%v", in, s.BackgroundPosX, s.BackgroundPosY)
		}
	}
	s = styleOf(t, "div{}")
	if s.BackgroundRepeat != BgRepeat || s.BackgroundPosX != 0 || s.BackgroundPosY != 0 || s.HasBackground {
		t.Error("defaults")
	}
}

func TestBackgroundShorthand(t *testing.T) {
	s := styleOf(t, "div{background:#112233 url(Tile.PNG) no-repeat center / cover}")
	if s.BackgroundColor != (types.Color{R: 0x11, G: 0x22, B: 0x33, A: 255}) || s.BackgroundImage != "Tile.PNG" ||
		s.BackgroundRepeat != BgNoRepeat || s.BackgroundPosX != 0.5 || s.BackgroundPosY != 0.5 ||
		s.BackgroundSize.Kind != BgSizeCover || !s.BackgroundExplicit {
		t.Errorf("%+v", s)
	}
	s = styleOf(t, "div{background:url(a.png) 10% 20%/50px 60px repeat-y red}")
	if s.BackgroundPosX != 0.1 || s.BackgroundPosY != 0.2 || s.BackgroundRepeat != BgRepeatY ||
		s.BackgroundSize.Width != px(50) || s.BackgroundSize.Height != px(60) || s.BackgroundColor.R != 255 {
		t.Errorf("%+v", s)
	}
	s = styleOf(t, "div{background:linear-gradient(to right, rgb(255, 0, 0), blue) left top / contain no-repeat}")
	if s.BackgroundGradient == nil || s.BackgroundGradient.Angle != 90 || s.BackgroundSize.Kind != BgSizeContain {
		t.Errorf("%+v", s.BackgroundGradient)
	}
	if s.BackgroundColor.A != 0 {
		t.Error("color should be transparent")
	}
	// resets earlier longhands
	s = styleOf(t, "div{background-image:url(a.png);background-repeat:no-repeat;background-size:cover} div{background:red}")
	if s.BackgroundImage != "" || s.BackgroundRepeat != BgRepeat || s.BackgroundSize.Kind != BgSizeAuto || s.BackgroundColor.R != 255 {
		t.Errorf("reset: %+v", s)
	}
	s = styleOf(t, "div{background:red} div{background:none}")
	if s.BackgroundColor.A != 0 || !s.BackgroundExplicit || s.HasBackground {
		t.Errorf("none: %+v", s)
	}
	s = styleOf(t, "div{background:transparent}")
	if !s.BackgroundExplicit || s.BackgroundColor.A != 0 {
		t.Error("transparent")
	}
	s = styleOf(t, "div{background:rgba(0, 0, 0, 0.5)}")
	if s.BackgroundColor.A != 128 || !s.HasBackground {
		t.Error("rgba")
	}
	s = styleOf(t, "div{background:url(data:image/svg+xml;base64,QUJDZGVm) repeat-x}")
	if s.BackgroundImage != "data:image/svg+xml;base64,QUJDZGVm" || s.BackgroundRepeat != BgRepeatX {
		t.Errorf("%q", s.BackgroundImage)
	}
	// layers: gradient first, color last
	s = styleOf(t, "div{background:linear-gradient(red, blue), url(x.png) blue}")
	if s.BackgroundGradient == nil || s.BackgroundColor.B != 255 {
		t.Errorf("%+v", s)
	}
}

func TestBackgroundInherit(t *testing.T) {
	d, _, b := page()
	p := el(d, b, "div", "id", "p")
	c := el(d, p, "div", "id", "c")
	tr := compute(d, `#p{background-image:linear-gradient(red,blue);background-size:cover;background-repeat:no-repeat;background-position:center}
#c{background-image:inherit;background-size:inherit;background-repeat:inherit;background-position:inherit}`, 800, false)
	cs := tr.Style(c)
	if cs.BackgroundGradient == nil || cs.BackgroundSize.Kind != BgSizeCover || cs.BackgroundRepeat != BgNoRepeat || cs.BackgroundPosX != 0.5 {
		t.Errorf("%+v", cs)
	}
	d, _, b = page()
	c = el(d, b, "div", "id", "c")
	tr = compute(d, `#c{background-image:url(a.png);background-repeat:no-repeat}
#c{background-image:initial;background-repeat:unset}`, 800, false)
	cs = tr.Style(c)
	if cs.BackgroundImage != "" || cs.BackgroundRepeat != BgRepeat {
		t.Errorf("%+v", cs)
	}
}

func TestBoxShadow(t *testing.T) {
	s := styleOf(t, "div{color:#00f;box-shadow:2px 4px}")
	if len(s.BoxShadows) != 1 {
		t.Fatal(s.BoxShadows)
	}
	b := s.BoxShadows[0]
	if b.OffsetX != 2 || b.OffsetY != 4 || b.Blur != 0 || b.Spread != 0 || b.Inset || b.Color != (types.Color{B: 255, A: 255}) {
		t.Errorf("%+v", b)
	}
	s = styleOf(t, "div{box-shadow:0 1px 3px 2px rgba(0,0,0,0.25), inset 1px 1px 0 red, blue -2px -3px 5px, #0f0 1px 2px inset}")
	if len(s.BoxShadows) != 4 {
		t.Fatalf("%d", len(s.BoxShadows))
	}
	a := s.BoxShadows[0]
	if a.Blur != 3 || a.Spread != 2 || a.Color != (types.Color{A: 64}) || a.Inset {
		t.Errorf("%+v", a)
	}
	if b := s.BoxShadows[1]; !b.Inset || b.Color.R != 255 || b.OffsetX != 1 {
		t.Errorf("%+v", b)
	}
	if b := s.BoxShadows[2]; b.OffsetX != -2 || b.OffsetY != -3 || b.Blur != 5 || b.Color.B != 255 {
		t.Errorf("%+v", b)
	}
	if b := s.BoxShadows[3]; !b.Inset || b.Color.G != 255 {
		t.Errorf("%+v", b)
	}
	// cap
	s = styleOf(t, "div{box-shadow:1px 1px red,2px 2px red,3px 3px red,4px 4px red,5px 5px red,6px 6px red}")
	if len(s.BoxShadows) != 4 || s.BoxShadows[3].OffsetX != 4 {
		t.Errorf("cap: %d", len(s.BoxShadows))
	}
	// none + negative blur clamp + em
	s = styleOf(t, "div{box-shadow:1px 1px red} div{box-shadow:none}")
	if len(s.BoxShadows) != 0 {
		t.Error("none")
	}
	s = styleOf(t, "div{box-shadow:1px 1px -4px red}")
	if s.BoxShadows[0].Blur != 0 {
		t.Error("blur clamp")
	}
	s = styleOf(t, "div{box-shadow:1em 0 red}")
	if s.BoxShadows[0].OffsetX != 16 {
		t.Error("em")
	}
	// invalid ignored
	s = styleOf(t, "div{box-shadow:1px red} div{box-shadow:foo}")
	if len(s.BoxShadows) != 0 {
		t.Error("invalid")
	}
	// inherit
	d, _, b2 := page()
	p := el(d, b2, "div", "id", "p")
	c := el(d, p, "div", "id", "c")
	tr := compute(d, "#p{box-shadow:1px 2px 3px red} #c{box-shadow:inherit}", 800, false)
	if len(tr.Style(c).BoxShadows) != 1 {
		t.Error("inherit")
	}
}

func TestGridTemplate(t *testing.T) {
	s := styleOf(t, "div{display:grid;grid-template-columns:repeat(auto-fill, minmax(240px, 1fr));grid-template-rows:100px auto}")
	g := s.GridTemplateColumns
	if g.AutoRepeat != GridRepeatAutoFill || g.AutoTrack == nil || g.AutoTrack.Kind != GridTrackMinMax ||
		g.AutoTrack.Min.Kind != GridTrackLength || g.AutoTrack.Min.Length != px(240) ||
		g.AutoTrack.Max.Kind != GridTrackFr || g.AutoTrack.Max.Fr != 1 || len(g.Tracks) != 0 {
		t.Errorf("%+v", g)
	}
	r := s.GridTemplateRows
	if len(r.Tracks) != 2 || r.Tracks[0].Length != px(100) || r.Tracks[1].Kind != GridTrackAuto {
		t.Errorf("%+v", r)
	}
	s = styleOf(t, "div{grid-template-columns:repeat(auto-fit, 100px)}")
	if g := s.GridTemplateColumns; g.AutoRepeat != GridRepeatAutoFit || g.AutoTrack.Length != px(100) {
		t.Errorf("%+v", g)
	}
	s = styleOf(t, "div{grid-template-columns:repeat(3, 1fr)}")
	g = s.GridTemplateColumns
	if len(g.Tracks) != 3 || g.AutoRepeat != GridRepeatNone {
		t.Fatalf("%+v", g)
	}
	for _, tr := range g.Tracks {
		if tr.Kind != GridTrackFr || tr.Fr != 1 {
			t.Errorf("%+v", tr)
		}
	}
	s = styleOf(t, "div{grid-template-columns:200px 2.5fr 10% 1rem min-content auto minmax(10px,auto)}")
	g = s.GridTemplateColumns
	if len(g.Tracks) != 7 || g.Tracks[1].Fr != 2.5 || g.Tracks[2].Length != (Length{10, UnitPercent}) ||
		g.Tracks[3].Length != (Length{1, UnitRem}) || g.Tracks[4].Kind != GridTrackAuto ||
		g.Tracks[6].Kind != GridTrackMinMax || g.Tracks[6].Max.Kind != GridTrackAuto {
		t.Errorf("%+v", g)
	}
	s = styleOf(t, "div{grid-template-columns:repeat(2, 50px 1fr) 20px}")
	if len(s.GridTemplateColumns.Tracks) != 5 {
		t.Errorf("%+v", s.GridTemplateColumns)
	}
	s = styleOf(t, "div{grid-template-columns:repeat(1000, 1px)}")
	if len(s.GridTemplateColumns.Tracks) != 64 {
		t.Errorf("cap %d", len(s.GridTemplateColumns.Tracks))
	}
	s = styleOf(t, "div{grid-template-columns:1fr 1fr} div{grid-template-columns:none}")
	if len(s.GridTemplateColumns.Tracks) != 0 {
		t.Error("none")
	}
	s = styleOf(t, "div{grid-template-columns:1fr 1fr} div{grid-template-columns:bogus}")
	if len(s.GridTemplateColumns.Tracks) != 2 {
		t.Error("invalid should be ignored")
	}
	d, _, b := page()
	p := el(d, b, "div", "id", "p")
	c := el(d, p, "div", "id", "c")
	tr := compute(d, "#p{grid-template-columns:1fr 2fr} #c{grid-template-columns:inherit}", 800, false)
	if len(tr.Style(c).GridTemplateColumns.Tracks) != 2 {
		t.Error("inherit")
	}
}

func TestGridPlacement(t *testing.T) {
	cases := []struct {
		in   string
		want GridSpan
	}{
		{"auto", GridSpan{}},
		{"span 2", GridSpan{Span: 2}},
		{"3", GridSpan{Start: 3}},
		{"1 / 3", GridSpan{Start: 1, End: 3}},
		{"1/-1", GridSpan{Start: 1, End: -1}},
		{"2 / span 3", GridSpan{Start: 2, Span: 3}},
		{"span 2 / 5", GridSpan{End: 5, Span: 2}},
		{"auto / auto", GridSpan{}},
	}
	for _, c := range cases {
		s := styleOf(t, "div{grid-column:"+c.in+";grid-row:"+c.in+"}")
		if s.GridColumn != c.want || s.GridRow != c.want {
			t.Errorf("%q: %+v %+v want %+v", c.in, s.GridColumn, s.GridRow, c.want)
		}
	}
	s := styleOf(t, "div{grid-column-start:2;grid-column-end:span 3;grid-row-start:1;grid-row-end:4}")
	if s.GridColumn != (GridSpan{Start: 2, Span: 3}) || s.GridRow != (GridSpan{Start: 1, End: 4}) {
		t.Errorf("%+v %+v", s.GridColumn, s.GridRow)
	}
	s = styleOf(t, "div{grid-column:1 / 3} div{grid-column:bogus 1 2}")
	if s.GridColumn != (GridSpan{Start: 1, End: 3}) {
		t.Errorf("invalid ignored: %+v", s.GridColumn)
	}
	s = styleOf(t, "div{grid-column:2} div{grid-column:initial}")
	if s.GridColumn != (GridSpan{}) {
		t.Error("initial")
	}
}

func TestGridGaps(t *testing.T) {
	s := styleOf(t, "div{grid-row-gap:10px;grid-column-gap:20px}")
	if s.RowGap != 10 || s.ColumnGap != 20 {
		t.Errorf("%v %v", s.RowGap, s.ColumnGap)
	}
	s = styleOf(t, "div{row-gap:5px;column-gap:6px}")
	if s.RowGap != 5 || s.ColumnGap != 6 {
		t.Error("plain gaps")
	}
	s = styleOf(t, "div{gap:7px 8px}")
	if s.RowGap != 7 || s.ColumnGap != 8 {
		t.Error("gap")
	}
}

func TestFloatClear(t *testing.T) {
	for in, want := range map[string]Float{"left": FloatLeft, "right": FloatRight, "none": FloatNone} {
		if s := inl(t, "float:"+in); s.Float != want {
			t.Errorf("float %s", in)
		}
	}
	for in, want := range map[string]Clear{"left": ClearLeft, "right": ClearRight, "both": ClearBoth, "none": ClearNone} {
		if s := inl(t, "clear:"+in); s.Clear != want {
			t.Errorf("clear %s", in)
		}
	}
	for _, c := range []struct {
		disp string
		want Display
	}{
		{"inline", DisplayBlock}, {"inline-block", DisplayBlock}, {"inline-flex", DisplayFlex},
		{"inline-grid", DisplayGrid}, {"block", DisplayBlock}, {"flex", DisplayFlex},
		{"grid", DisplayGrid}, {"list-item", DisplayListItem}, {"table", DisplayTable},
	} {
		s := inl(t, "float:left;display:"+c.disp)
		if s.Float != FloatLeft || s.Display != c.want {
			t.Errorf("float+%s: %v", c.disp, s.Display)
		}
	}
	s := inl(t, "float:right;position:absolute")
	if s.Float != FloatNone || s.Display != DisplayBlock {
		t.Errorf("abs float: %v %v", s.Float, s.Display)
	}
	s = inl(t, "float:right;position:fixed;display:inline-flex")
	if s.Float != FloatNone || s.Display != DisplayFlex {
		t.Errorf("fixed float: %v %v", s.Float, s.Display)
	}
	s = inl(t, "float:left;display:none")
	if s.Display != DisplayNone {
		t.Error("none stays none")
	}
	s = inl(t, "float:left;float:inherit")
	if s.Float != FloatNone {
		t.Error("inherit from default parent")
	}
	// float is not inherited
	d, _, b := page()
	p := el(d, b, "div", "style", "float:left")
	c := el(d, p, "span")
	tr := compute(d, "", 800, false)
	if tr.Style(c).Float != FloatNone || tr.Style(c).Display != DisplayInline {
		t.Error("float inherited")
	}
}

func TestObjectFitTextOverflow(t *testing.T) {
	for in, want := range map[string]ObjectFit{
		"fill": ObjectFitFill, "contain": ObjectFitContain, "cover": ObjectFitCover,
		"none": ObjectFitNone, "scale-down": ObjectFitContain,
	} {
		s := inl(t, "object-fit:"+in)
		if s.ObjectFit != want {
			t.Errorf("object-fit %s: %v", in, s.ObjectFit)
		}
	}
	for o, str := range map[ObjectFit]string{ObjectFitFill: "fill", ObjectFitContain: "contain", ObjectFitCover: "cover", ObjectFitNone: "none"} {
		if o.String() != str {
			t.Errorf("String %v", o)
		}
	}
	if s := inl(t, "object-fit:bogus"); s.ObjectFit != ObjectFitFill {
		t.Error("bogus")
	}
	if s := inl(t, "text-overflow:ellipsis"); s.TextOverflow != TextOverflowEllipsis {
		t.Error("ellipsis")
	}
	if s := inl(t, "text-overflow:ellipsis;text-overflow:clip"); s.TextOverflow != TextOverflowClip {
		t.Error("clip")
	}
	if s := inl(t, "text-overflow:ellipsis;text-overflow:initial"); s.TextOverflow != TextOverflowClip {
		t.Error("initial")
	}
	d, _, b := page()
	p := el(d, b, "div", "style", "object-fit:cover;text-overflow:ellipsis")
	c := el(d, p, "div", "style", "object-fit:inherit;text-overflow:inherit")
	tr := compute(d, "", 800, false)
	if tr.Style(c).ObjectFit != ObjectFitCover || tr.Style(c).TextOverflow != TextOverflowEllipsis {
		t.Error("inherit keyword")
	}
}

func TestExpandBackgroundLonghands(t *testing.T) {
	out := ExpandShorthand(Declaration{Prop: "background", Value: "red"})
	m := map[string]string{}
	for _, d := range out {
		m[d.Prop] = d.Value
	}
	want := map[string]string{"background-color": "red", "background-image": "none", "background-repeat": "repeat",
		"background-position": "0% 0%", "background-size": "auto"}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s=%q want %q", k, m[k], v)
		}
	}
	out = ExpandShorthand(Declaration{Prop: "background", Value: "inherit"})
	if len(out) != 5 {
		t.Errorf("inherit expands to %d", len(out))
	}
}
