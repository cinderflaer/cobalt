package css

import "strings"

var cssWide = map[string]bool{"inherit": true, "initial": true, "unset": true, "revert": true, "revert-layer": true}

var sides = [4]string{"top", "right", "bottom", "left"}

var shorthandLonghands = func() map[string][]string {
	m := map[string][]string{
		"border-radius":   {"border-radius"},
		"background":      {"background-color"},
		"font":            {"font-style", "font-weight", "font-size", "line-height", "font-family"},
		"flex":            {"flex-grow", "flex-shrink", "flex-basis"},
		"flex-flow":       {"flex-direction", "flex-wrap"},
		"gap":             {"row-gap", "column-gap"},
		"grid-gap":        {"row-gap", "column-gap"},
		"overflow":        {"overflow-x", "overflow-y"},
		"text-decoration": {"text-decoration-line"},
		"list-style":      {"list-style-type"},
		"inset":           {"top", "right", "bottom", "left"},
	}
	for _, p := range []string{"margin", "padding"} {
		m[p] = []string{p + "-top", p + "-right", p + "-bottom", p + "-left"}
	}
	for _, k := range []string{"width", "style", "color"} {
		l := make([]string, 4)
		for i, s := range sides {
			l[i] = "border-" + s + "-" + k
		}
		m["border-"+k] = l
	}
	var all []string
	for _, s := range sides {
		l := []string{"border-" + s + "-width", "border-" + s + "-style", "border-" + s + "-color"}
		m["border-"+s] = l
		all = append(all, l...)
	}
	m["border"] = all
	return m
}()

// ExpandShorthand expands a shorthand declaration into longhands. Non-shorthand
// declarations are returned unchanged.
func ExpandShorthand(d Declaration) []Declaration {
	return expandInto(nil, d.Prop, d.Value, d.Important)
}

func box4(v string) ([4]string, bool) {
	t := splitTopWS(v)
	switch len(t) {
	case 1:
		return [4]string{t[0], t[0], t[0], t[0]}, true
	case 2:
		return [4]string{t[0], t[1], t[0], t[1]}, true
	case 3:
		return [4]string{t[0], t[1], t[2], t[1]}, true
	case 4:
		return [4]string{t[0], t[1], t[2], t[3]}, true
	}
	return [4]string{}, false
}

func isBorderStyle(s string) bool {
	switch s {
	case "none", "hidden", "solid", "dashed", "dotted", "double", "groove", "ridge", "inset", "outset":
		return true
	}
	return false
}

func isBorderWidth(s string) bool {
	if s == "thin" || s == "medium" || s == "thick" {
		return true
	}
	l, ok := ParseLength(s)
	return ok && l.Unit != UnitAuto && l.Unit != UnitNone
}

func expandInto(buf []Declaration, prop, val string, imp bool) []Declaration {
	emit := func(p, v string) { buf = append(buf, Declaration{Prop: p, Value: v, Important: imp}) }
	lv := strings.ToLower(strings.TrimSpace(val))
	if lh, ok := shorthandLonghands[prop]; ok {
		if cssWide[lv] {
			for _, p := range lh {
				emit(p, lv)
			}
			return buf
		}
	} else {
		emit(prop, val)
		return buf
	}
	switch prop {
	case "margin", "padding":
		if b, ok := box4(val); ok {
			for i, s := range sides {
				emit(prop+"-"+s, b[i])
			}
		}
	case "inset":
		if b, ok := box4(val); ok {
			for i, s := range sides {
				emit(s, b[i])
			}
		}
	case "border-width", "border-style", "border-color":
		if b, ok := box4(val); ok {
			k := prop[7:]
			for i, s := range sides {
				emit("border-"+s+"-"+k, b[i])
			}
		}
	case "border", "border-top", "border-right", "border-bottom", "border-left":
		w, st, c := "medium", "none", "currentcolor"
		for _, t := range splitTopWS(val) {
			lt := strings.ToLower(t)
			switch {
			case isBorderStyle(lt):
				st = lt
			case isBorderWidth(lt):
				w = lt
			default:
				c = t
			}
		}
		for i, s := range sides {
			if prop == "border" || prop == "border-"+s {
				_ = i
				emit("border-"+s+"-width", w)
				emit("border-"+s+"-style", st)
				emit("border-"+s+"-color", c)
			}
		}
	case "border-radius":
		t := splitTopWS(strings.SplitN(val, "/", 2)[0])
		if len(t) > 0 {
			emit("border-radius", t[0])
		}
	case "background":
		col := "transparent"
		for _, t := range splitTopWS(val) {
			if _, ok := ParseColor(t); ok {
				col = t
			}
		}
		emit("background-color", col)
	case "font":
		expandFont(val, emit)
	case "flex":
		g, s, b := "1", "1", "auto"
		switch lv {
		case "none":
			g, s = "0", "0"
		case "auto":
		case "initial":
			g = "0"
		default:
			nums := 0
			b = "0%"
			for _, t := range splitTopWS(val) {
				if _, ok := ParseNumber(t); ok && nums < 2 {
					if nums == 0 {
						g = t
					} else {
						s = t
					}
					nums++
				} else {
					b = t
				}
			}
		}
		emit("flex-grow", g)
		emit("flex-shrink", s)
		emit("flex-basis", b)
	case "flex-flow":
		for _, t := range splitTopWS(lv) {
			if strings.HasPrefix(t, "row") || strings.HasPrefix(t, "column") {
				emit("flex-direction", t)
			} else {
				emit("flex-wrap", t)
			}
		}
	case "gap", "grid-gap":
		t := splitTopWS(val)
		if len(t) == 1 {
			emit("row-gap", t[0])
			emit("column-gap", t[0])
		} else if len(t) == 2 {
			emit("row-gap", t[0])
			emit("column-gap", t[1])
		}
	case "overflow":
		t := splitTopWS(val)
		if len(t) == 1 {
			emit("overflow-x", t[0])
			emit("overflow-y", t[0])
		} else if len(t) == 2 {
			emit("overflow-x", t[0])
			emit("overflow-y", t[1])
		}
	case "text-decoration":
		line := []string{}
		for _, t := range splitTopWS(lv) {
			if t == "underline" || t == "line-through" || t == "overline" {
				line = append(line, t)
			}
		}
		if len(line) == 0 {
			emit("text-decoration-line", "none")
		} else {
			emit("text-decoration-line", strings.Join(line, " "))
		}
	case "list-style":
		typ := "disc"
		for _, t := range splitTopWS(lv) {
			if _, ok := listTypes[t]; ok {
				typ = t
				break
			}
		}
		emit("list-style-type", typ)
	}
	return buf
}

func isFontWeight(t string) bool {
	switch t {
	case "bold", "bolder", "lighter":
		return true
	}
	n, ok := ParseNumber(t)
	return ok && n >= 1 && n <= 1000
}

func expandFont(val string, emit func(p, v string)) {
	toks := splitTopWS(val)
	style, weight := "normal", "normal"
	i := 0
	for ; i < len(toks); i++ {
		lt := strings.ToLower(toks[i])
		switch {
		case lt == "normal" || lt == "small-caps":
		case lt == "italic" || lt == "oblique":
			style = lt
		case isFontWeight(lt):
			weight = lt
		default:
			goto size
		}
	}
size:
	if i >= len(toks) {
		return
	}
	sz, lh := toks[i], "normal"
	if k := strings.IndexByte(sz, '/'); k >= 0 {
		sz, lh = sz[:k], sz[k+1:]
		if lh == "" && i+1 < len(toks) {
			i++
			lh = toks[i]
		}
	} else if i+1 < len(toks) && strings.HasPrefix(toks[i+1], "/") {
		i++
		lh = toks[i][1:]
		if lh == "" && i+1 < len(toks) {
			i++
			lh = toks[i]
		}
	}
	i++
	if i >= len(toks) {
		return
	}
	emit("font-style", style)
	emit("font-weight", weight)
	emit("font-size", sz)
	emit("line-height", lh)
	emit("font-family", strings.Join(toks[i:], " "))
}
