package css

import (
	"math"
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/types"
)

// ---- exported types ----

type BackgroundRepeat uint8

const (
	BgRepeat BackgroundRepeat = iota
	BgNoRepeat
	BgRepeatX
	BgRepeatY
)

func (r BackgroundRepeat) String() string {
	switch r {
	case BgNoRepeat:
		return "no-repeat"
	case BgRepeatX:
		return "repeat-x"
	case BgRepeatY:
		return "repeat-y"
	}
	return "repeat"
}

type BackgroundSizeKind uint8

const (
	BgSizeAuto BackgroundSizeKind = iota
	BgSizeCover
	BgSizeContain
	BgSizeLength
)

type BackgroundSize struct {
	Kind   BackgroundSizeKind
	Width  Length
	Height Length
}

// FitString maps the size to an image fit mode name ("" for auto).
func (s BackgroundSize) FitString() string {
	switch s.Kind {
	case BgSizeCover:
		return "cover"
	case BgSizeContain:
		return "contain"
	case BgSizeLength:
		return "fill"
	}
	return ""
}

// LinearGradient is a parsed linear-gradient(). Angle is in CSS degrees.
type LinearGradient struct {
	Angle float32
	Stops []types.GradientStop
}

type BoxShadow struct {
	OffsetX float32
	OffsetY float32
	Blur    float32
	Spread  float32
	Color   types.Color
	Inset   bool
}

const maxBoxShadows = 4

type GridTrackKind uint8

const (
	GridTrackLength GridTrackKind = iota
	GridTrackFr
	GridTrackAuto
	GridTrackMinMax
)

type GridTrack struct {
	Kind   GridTrackKind
	Length Length
	Fr     float32
	Min    *GridTrack
	Max    *GridTrack
}

type GridAutoRepeat uint8

const (
	GridRepeatNone GridAutoRepeat = iota
	GridRepeatAutoFill
	GridRepeatAutoFit
)

type GridTemplate struct {
	Tracks     []GridTrack
	AutoRepeat GridAutoRepeat
	AutoTrack  *GridTrack
}

type GridSpan struct {
	Start int // 1-based explicit line start (0 = auto)
	End   int // 1-based explicit line end (0 = auto; negative counts from the end)
	Span  int // explicit span N (0 = unset)
}

type Float uint8

const (
	FloatNone Float = iota
	FloatLeft
	FloatRight
)

type Clear uint8

const (
	ClearNone Clear = iota
	ClearLeft
	ClearRight
	ClearBoth
)

type ObjectFit uint8

const (
	ObjectFitFill ObjectFit = iota
	ObjectFitContain
	ObjectFitCover
	ObjectFitNone
)

func (o ObjectFit) String() string {
	switch o {
	case ObjectFitContain:
		return "contain"
	case ObjectFitCover:
		return "cover"
	case ObjectFitNone:
		return "none"
	}
	return "fill"
}

type TextOverflow uint8

const (
	TextOverflowClip TextOverflow = iota
	TextOverflowEllipsis
)

const maxGridTracks = 64

// ---- property application ----

// applyModern handles the modern properties. v is trimmed original-case text,
// lv its lowercase form.
func (c *computer) applyModern(cs *ComputedStyle, prop, v, lv string) {
	switch prop {
	case "background-image":
		c.setBackgroundImage(cs, v)
	case "background-size":
		if s, ok := parseBgSize(lv); ok {
			cs.BackgroundSize = s
		}
	case "background-repeat":
		if r, ok := parseBgRepeat(lv); ok {
			cs.BackgroundRepeat = r
		}
	case "background-position":
		if x, y, ok := parseBgPos(lv); ok {
			cs.BackgroundPosX, cs.BackgroundPosY = x, y
		}
	case "box-shadow":
		c.setBoxShadow(cs, v, lv)
	case "grid-template-columns", "grid-template-rows":
		t, ok := parseGridTemplate(lv)
		if !ok {
			return
		}
		if prop == "grid-template-columns" {
			cs.GridTemplateColumns = t
		} else {
			cs.GridTemplateRows = t
		}
	case "grid-column", "grid-row":
		g, ok := parseGridLine(lv)
		if !ok {
			return
		}
		if prop == "grid-column" {
			cs.GridColumn = g
		} else {
			cs.GridRow = g
		}
	case "grid-column-start", "grid-column-end", "grid-row-start", "grid-row-end":
		line, span, ok := parseGridPart(lv)
		if !ok {
			return
		}
		g := &cs.GridColumn
		if strings.HasPrefix(prop, "grid-row") {
			g = &cs.GridRow
		}
		if strings.HasSuffix(prop, "-start") {
			g.Start = line
		} else {
			g.End = line
		}
		if span > 0 {
			g.Span = span
		}
	case "float":
		switch lv {
		case "left", "inline-start":
			cs.Float = FloatLeft
		case "right", "inline-end":
			cs.Float = FloatRight
		case "none":
			cs.Float = FloatNone
		}
	case "clear":
		switch lv {
		case "none":
			cs.Clear = ClearNone
		case "left":
			cs.Clear = ClearLeft
		case "right":
			cs.Clear = ClearRight
		case "both":
			cs.Clear = ClearBoth
		}
	case "object-fit":
		switch lv {
		case "fill":
			cs.ObjectFit = ObjectFitFill
		case "contain", "scale-down":
			cs.ObjectFit = ObjectFitContain
		case "cover":
			cs.ObjectFit = ObjectFitCover
		case "none":
			cs.ObjectFit = ObjectFitNone
		}
	case "text-overflow":
		switch lv {
		case "clip":
			cs.TextOverflow = TextOverflowClip
		case "ellipsis":
			cs.TextOverflow = TextOverflowEllipsis
		}
	}
}

// ---- backgrounds ----

func hasPrefixFold(s, p string) bool {
	return len(s) >= len(p) && strings.EqualFold(s[:len(p)], p)
}

// funcArgs returns the inner text of name(...) if s is exactly such a call.
func funcArgs(s, name string) (string, bool) {
	s = strings.TrimSpace(s)
	if !hasPrefixFold(s, name+"(") || !strings.HasSuffix(s, ")") {
		return "", false
	}
	return s[len(name)+1 : len(s)-1], true
}

func parseURLValue(s string) (string, bool) {
	in, ok := funcArgs(s, "url")
	if !ok {
		return "", false
	}
	in = strings.TrimSpace(in)
	if len(in) >= 2 && (in[0] == '"' || in[0] == '\'') && in[len(in)-1] == in[0] {
		in = in[1 : len(in)-1]
	}
	if in == "" {
		return "", false
	}
	return in, true
}

func (c *computer) setBackgroundImage(cs *ComputedStyle, v string) {
	for _, layer := range splitTop(v, ',') {
		layer = strings.TrimSpace(layer)
		if strings.EqualFold(layer, "none") {
			cs.BackgroundImage, cs.BackgroundGradient = "", nil
			return
		}
		if u, ok := parseURLValue(layer); ok {
			cs.BackgroundImage, cs.BackgroundGradient = u, nil
			return
		}
		if in, ok := funcArgs(layer, "linear-gradient"); ok {
			if g := parseLinearGradient(in, cs.Color); g != nil {
				cs.BackgroundImage, cs.BackgroundGradient = "", g
				return
			}
		}
	}
}

func parseAngle(s string) (float32, bool) {
	f, rest, ok := parseNumber(s)
	if !ok {
		return 0, false
	}
	switch strings.ToLower(rest) {
	case "deg":
	case "turn":
		f *= 360
	case "rad":
		f *= 180 / math.Pi
	case "grad":
		f *= 0.9
	default:
		if f == 0 && rest == "" {
			break
		}
		return 0, false
	}
	v, ok := clampFinite32(f)
	return v, ok
}

func parseGradientDirection(s string) (float32, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if rest, ok := strings.CutPrefix(s, "to "); ok {
		f := strings.Fields(rest)
		has := func(k string) bool {
			for _, x := range f {
				if x == k {
					return true
				}
			}
			return false
		}
		switch len(f) {
		case 1:
			switch f[0] {
			case "top":
				return 0, true
			case "right":
				return 90, true
			case "bottom":
				return 180, true
			case "left":
				return 270, true
			}
		case 2:
			switch {
			case has("top") && has("right"):
				return 45, true
			case has("bottom") && has("right"):
				return 135, true
			case has("bottom") && has("left"):
				return 225, true
			case has("top") && has("left"):
				return 315, true
			}
		}
		return 0, false
	}
	return parseAngle(s)
}

func parseLinearGradient(args string, cur types.Color) *LinearGradient {
	parts := splitTop(args, ',')
	g := &LinearGradient{Angle: 180}
	if len(parts) > 0 {
		if a, ok := parseGradientDirection(parts[0]); ok {
			g.Angle = a
			parts = parts[1:]
		}
	}
	type stop struct {
		col types.Color
		pos float32
		set bool
	}
	var stops []stop
	for _, p := range parts {
		var col types.Color
		haveCol := false
		var poss []float32
		bad := false
		for _, t := range splitTopWS(p) {
			if !haveCol {
				if IsCurrentColor(t) {
					col, haveCol = cur, true
					continue
				}
				if cc, ok := ParseColor(t); ok {
					col, haveCol = cc, true
					continue
				}
			}
			if l, ok := ParseLength(t); ok && l.Unit == UnitPercent {
				poss = append(poss, l.Value/100)
			} else if ok && l.Unit == UnitPx && l.Value == 0 {
				poss = append(poss, 0)
			} else {
				bad = true
			}
		}
		if bad || !haveCol || len(poss) > 2 {
			continue // invalid stop or color hint
		}
		if len(poss) == 0 {
			stops = append(stops, stop{col: col})
			continue
		}
		for _, ps := range poss {
			stops = append(stops, stop{col, max(0, min(1, ps)), true})
		}
	}
	if len(stops) < 2 {
		return nil
	}
	if !stops[0].set {
		stops[0].pos, stops[0].set = 0, true
	}
	if n := len(stops) - 1; !stops[n].set {
		stops[n].pos, stops[n].set = 1, true
	}
	prev := stops[0].pos
	for i := range stops {
		if stops[i].set {
			if stops[i].pos < prev {
				stops[i].pos = prev
			}
			prev = stops[i].pos
		}
	}
	for i := 1; i < len(stops); i++ {
		if stops[i].set {
			continue
		}
		j := i
		for !stops[j].set {
			j++
		}
		a, b := stops[i-1].pos, stops[j].pos
		n := float32(j - i + 1)
		for k := i; k < j; k++ {
			stops[k].pos = a + (b-a)*float32(k-i+1)/n
			stops[k].set = true
		}
	}
	g.Stops = make([]types.GradientStop, len(stops))
	for i, s := range stops {
		g.Stops[i] = types.GradientStop{Color: s.col, Pos: s.pos}
	}
	return g
}

func parseBgRepeat(lv string) (BackgroundRepeat, bool) {
	t := strings.Fields(lv)
	switch len(t) {
	case 1:
		switch t[0] {
		case "repeat":
			return BgRepeat, true
		case "no-repeat":
			return BgNoRepeat, true
		case "repeat-x":
			return BgRepeatX, true
		case "repeat-y":
			return BgRepeatY, true
		}
	case 2:
		a, b := t[0], t[1]
		ok := func(x string) bool { return x == "repeat" || x == "no-repeat" }
		if !ok(a) || !ok(b) {
			return 0, false
		}
		switch {
		case a == b && a == "repeat":
			return BgRepeat, true
		case a == b:
			return BgNoRepeat, true
		case a == "repeat":
			return BgRepeatX, true
		default:
			return BgRepeatY, true
		}
	}
	return 0, false
}

func parseBgSize(lv string) (BackgroundSize, bool) {
	t := strings.Fields(lv)
	if len(t) == 1 {
		switch t[0] {
		case "cover":
			return BackgroundSize{Kind: BgSizeCover}, true
		case "contain":
			return BackgroundSize{Kind: BgSizeContain}, true
		}
	}
	if len(t) < 1 || len(t) > 2 {
		return BackgroundSize{}, false
	}
	var ls [2]Length
	ls[1] = Length{Unit: UnitAuto}
	for i, x := range t {
		l, ok := ParseLength(x)
		if !ok || l.Unit == UnitNone || l.Value < 0 {
			return BackgroundSize{}, false
		}
		ls[i] = l
	}
	if ls[0].IsAuto() && ls[1].IsAuto() {
		return BackgroundSize{}, true
	}
	return BackgroundSize{Kind: BgSizeLength, Width: ls[0], Height: ls[1]}, true
}

func isPosKeyword(s string) bool {
	switch s {
	case "left", "right", "top", "bottom", "center":
		return true
	}
	return false
}

func posComponent(t string) (float32, bool) {
	switch t {
	case "left", "top":
		return 0, true
	case "center":
		return 0.5, true
	case "right", "bottom":
		return 1, true
	}
	l, ok := ParseLength(t)
	if !ok || l.Unit == UnitAuto || l.Unit == UnitNone {
		return 0, false
	}
	if l.Unit == UnitPercent {
		return l.Value / 100, true
	}
	return 0, true // absolute offsets are not representable as a fraction
}

func parseBgPos(lv string) (x, y float32, ok bool) {
	t := strings.Fields(lv)
	switch len(t) {
	case 1:
		switch t[0] {
		case "top", "bottom":
			y, ok = posComponent(t[0])
			return 0.5, y, ok
		case "center":
			return 0.5, 0.5, true
		}
		x, ok = posComponent(t[0])
		return x, 0.5, ok
	case 2:
		a, b := t[0], t[1]
		if a == "top" || a == "bottom" || b == "left" || b == "right" {
			a, b = b, a
		}
		if a == "top" || a == "bottom" || b == "left" || b == "right" {
			return 0, 0, false
		}
		x, ok1 := posComponent(a)
		y, ok2 := posComponent(b)
		return x, y, ok1 && ok2
	}
	return 0, 0, false
}

// padSlash surrounds top-level '/' with spaces.
func padSlash(s string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		switch ch := s[i]; ch {
		case '"', '\'':
			j := skipString(s, i)
			b.WriteString(s[i:j])
			i = j - 1
			continue
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '/':
			if depth == 0 {
				b.WriteString(" / ")
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isSizeToken(t string) bool {
	if t == "cover" || t == "contain" || t == "auto" {
		return true
	}
	l, ok := ParseLength(t)
	return ok && l.Unit != UnitNone
}

func isImageToken(t string) bool {
	return hasPrefixFold(t, "url(") || hasPrefixFold(t, "linear-gradient(") ||
		hasPrefixFold(t, "radial-gradient(") || hasPrefixFold(t, "conic-gradient(") ||
		hasPrefixFold(t, "repeating-linear-gradient(") || hasPrefixFold(t, "repeating-radial-gradient(")
}

func expandBackground(val string, emit func(p, v string)) {
	col, img, size := "transparent", "none", "auto"
	var rep []string
	var pos []string
	for li, layer := range splitTop(val, ',') {
		first := li == 0
		inSize := false
		var lpos, lrep, lsize []string
		var limg string
		for _, t := range splitTopWS(padSlash(layer)) {
			lt := strings.ToLower(t)
			switch {
			case t == "/":
				inSize = true
			case inSize && len(lsize) < 2 && isSizeToken(lt) && !(len(lsize) == 1 && (lsize[0] == "cover" || lsize[0] == "contain")):
				lsize = append(lsize, lt)
			case isImageToken(t):
				limg = t
			case lt == "none":
			case lt == "repeat" || lt == "no-repeat" || lt == "repeat-x" || lt == "repeat-y" || lt == "space" || lt == "round":
				lrep = append(lrep, lt)
			case isPosKeyword(lt):
				lpos = append(lpos, lt)
			case lt == "scroll" || lt == "fixed" || lt == "local" || lt == "border-box" ||
				lt == "padding-box" || lt == "content-box" || lt == "text":
			default:
				if IsCurrentColor(t) {
					col = t
				} else if _, ok := ParseColor(t); ok {
					col = t
				} else if l, ok := ParseLength(t); ok && l.Unit != UnitAuto && l.Unit != UnitNone {
					lpos = append(lpos, lt)
				}
			}
		}
		if first {
			if limg != "" {
				img = limg
			}
			rep, pos = lrep, lpos
			if len(lsize) > 0 {
				size = strings.Join(lsize, " ")
			}
		}
	}
	repv := "repeat"
	if len(rep) > 0 {
		repv = strings.Join(rep, " ")
	}
	posv := "0% 0%"
	if len(pos) > 0 {
		posv = strings.Join(pos, " ")
	}
	emit("background-color", col)
	emit("background-image", img)
	emit("background-repeat", repv)
	emit("background-position", posv)
	emit("background-size", size)
}

// ---- box shadows ----

func (c *computer) setBoxShadow(cs *ComputedStyle, v, lv string) {
	if lv == "none" {
		cs.BoxShadows = nil
		return
	}
	var out []BoxShadow
	for _, part := range splitTop(v, ',') {
		sh := BoxShadow{Color: cs.Color}
		var nums []float32
		for _, t := range splitTopWS(part) {
			switch {
			case strings.EqualFold(t, "inset"):
				sh.Inset = true
				continue
			case IsCurrentColor(t):
				sh.Color = cs.Color
				continue
			}
			if l, ok := ParseLength(t); ok && l.Unit != UnitAuto && l.Unit != UnitNone && l.Unit != UnitPercent {
				nums = append(nums, c.lenPx(l, cs.FontSize))
			} else if col, ok := ParseColor(t); ok {
				sh.Color = col
			} else {
				return // invalid declaration
			}
		}
		if len(nums) < 2 || len(nums) > 4 {
			return
		}
		sh.OffsetX, sh.OffsetY = nums[0], nums[1]
		if len(nums) > 2 {
			sh.Blur = max(0, nums[2])
		}
		if len(nums) > 3 {
			sh.Spread = nums[3]
		}
		if len(out) < maxBoxShadows {
			out = append(out, sh)
		}
	}
	cs.BoxShadows = out
}

// ---- grid ----

func parseGridTrack(t string) (GridTrack, bool) {
	t = strings.TrimSpace(t)
	switch t {
	case "auto", "min-content", "max-content":
		return GridTrack{Kind: GridTrackAuto}, true
	}
	if in, ok := funcArgs(t, "minmax"); ok {
		a := splitTop(in, ',')
		if len(a) != 2 {
			return GridTrack{}, false
		}
		mn, ok1 := parseGridTrack(a[0])
		mx, ok2 := parseGridTrack(a[1])
		if !ok1 || !ok2 || mn.Kind == GridTrackMinMax || mx.Kind == GridTrackMinMax {
			return GridTrack{}, false
		}
		return GridTrack{Kind: GridTrackMinMax, Min: &mn, Max: &mx}, true
	}
	if in, ok := funcArgs(t, "fit-content"); ok {
		if _, ok := parseGridTrack(in); !ok {
			return GridTrack{}, false
		}
		return GridTrack{Kind: GridTrackAuto}, true
	}
	if n, ok := strings.CutSuffix(t, "fr"); ok {
		f, ok := ParseNumber(n)
		if !ok || f < 0 {
			return GridTrack{}, false
		}
		return GridTrack{Kind: GridTrackFr, Fr: f}, true
	}
	l, ok := ParseLength(t)
	if !ok || l.Unit == UnitAuto || l.Unit == UnitNone || l.Value < 0 {
		return GridTrack{}, false
	}
	return GridTrack{Kind: GridTrackLength, Length: l}, true
}

func parseGridTemplate(lv string) (GridTemplate, bool) {
	var gt GridTemplate
	if lv == "none" {
		return gt, true
	}
	toks := splitTopWS(lv)
	if len(toks) == 0 {
		return gt, false
	}
	for _, t := range toks {
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			continue // line names
		}
		if in, ok := funcArgs(t, "repeat"); ok {
			a := splitTop(in, ',')
			if len(a) != 2 {
				return GridTemplate{}, false
			}
			cnt := strings.TrimSpace(a[0])
			var tracks []GridTrack
			for _, x := range splitTopWS(a[1]) {
				if strings.HasPrefix(x, "[") {
					continue
				}
				tr, ok := parseGridTrack(x)
				if !ok {
					return GridTemplate{}, false
				}
				tracks = append(tracks, tr)
			}
			if len(tracks) == 0 {
				return GridTemplate{}, false
			}
			if cnt == "auto-fill" || cnt == "auto-fit" {
				if gt.AutoRepeat != GridRepeatNone {
					return GridTemplate{}, false
				}
				gt.AutoRepeat = GridRepeatAutoFill
				if cnt == "auto-fit" {
					gt.AutoRepeat = GridRepeatAutoFit
				}
				tr := tracks[0]
				gt.AutoTrack = &tr
				continue
			}
			n, err := strconv.Atoi(cnt)
			if err != nil || n < 1 {
				return GridTemplate{}, false
			}
			for i := 0; i < n && len(gt.Tracks) < maxGridTracks; i++ {
				for _, tr := range tracks {
					if len(gt.Tracks) < maxGridTracks {
						gt.Tracks = append(gt.Tracks, tr)
					}
				}
			}
			continue
		}
		tr, ok := parseGridTrack(t)
		if !ok {
			return GridTemplate{}, false
		}
		if len(gt.Tracks) < maxGridTracks {
			gt.Tracks = append(gt.Tracks, tr)
		}
	}
	return gt, true
}

// parseGridPart parses `auto`, `<int>`, or `span <n>`.
func parseGridPart(s string) (line, span int, ok bool) {
	f := strings.Fields(s)
	switch len(f) {
	case 1:
		if f[0] == "auto" {
			return 0, 0, true
		}
		n, err := strconv.Atoi(f[0])
		if err != nil || n == 0 {
			return 0, 0, false
		}
		return n, 0, true
	case 2:
		if f[0] == "span" {
			n, err := strconv.Atoi(f[1])
			if err != nil || n < 1 {
				return 0, 0, false
			}
			return 0, n, true
		}
	}
	return 0, 0, false
}

func parseGridLine(lv string) (GridSpan, bool) {
	parts := strings.Split(lv, "/")
	if len(parts) > 2 {
		return GridSpan{}, false
	}
	var g GridSpan
	l, sp, ok := parseGridPart(parts[0])
	if !ok {
		return GridSpan{}, false
	}
	g.Start, g.Span = l, sp
	if len(parts) == 2 {
		l, sp, ok = parseGridPart(parts[1])
		if !ok {
			return GridSpan{}, false
		}
		g.End = l
		if sp > 0 {
			g.Span = sp
		}
	}
	return g, true
}
