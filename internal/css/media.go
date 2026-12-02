package css

import "strings"

// MediaEnv describes the environment for @media evaluation.
type MediaEnv struct {
	Width, Height float32
	Dark          bool
}

type mediaCond struct {
	feature string // lowercase, e.g. "min-width"
	value   string
	op      string // for range syntax: ">=", "<=", ">", "<", "=" ; empty for colon syntax
}

// MediaQuery is one comma-separated entry of a media query list.
type MediaQuery struct {
	Not    bool
	Type   string // "all", "screen", "print", ...
	Conds  []mediaCond
	Always bool // unparseable -> never matches
	Bad    bool
}

// ParseMediaQueries parses a media query list.
func ParseMediaQueries(q string) []MediaQuery {
	q = strings.TrimSpace(strings.ToLower(q))
	if q == "" {
		return []MediaQuery{{Type: "all"}}
	}
	var out []MediaQuery
	for _, part := range splitTop(q, ',') {
		out = append(out, parseOneMedia(strings.TrimSpace(part)))
	}
	return out
}

func parseOneMedia(p string) MediaQuery {
	mq := MediaQuery{Type: "all"}
	toks := splitTopWS(p)
	i := 0
	if i < len(toks) && toks[i] == "not" {
		mq.Not = true
		i++
	} else if i < len(toks) && toks[i] == "only" {
		i++
	}
	if i < len(toks) && !strings.HasPrefix(toks[i], "(") {
		mq.Type = toks[i]
		i++
		if i < len(toks) && toks[i] == "and" {
			i++
		}
	}
	// remaining: (cond) [and (cond)]*  -- range conds may contain spaces inside parens (kept by splitTopWS)
	for ; i < len(toks); i++ {
		t := toks[i]
		if t == "and" {
			continue
		}
		if !strings.HasPrefix(t, "(") || !strings.HasSuffix(t, ")") {
			mq.Bad = true
			continue
		}
		inner := strings.TrimSpace(t[1 : len(t)-1])
		if c, ok := parseMediaCond(inner); ok {
			mq.Conds = append(mq.Conds, c)
		} else {
			mq.Bad = true
		}
	}
	return mq
}

func parseMediaCond(in string) (mediaCond, bool) {
	if c := strings.IndexByte(in, ':'); c >= 0 {
		return mediaCond{feature: strings.TrimSpace(in[:c]), value: strings.TrimSpace(in[c+1:])}, true
	}
	for _, op := range []string{">=", "<=", ">", "<", "="} {
		if k := strings.Index(in, op); k >= 0 {
			return mediaCond{feature: strings.TrimSpace(in[:k]), op: op, value: strings.TrimSpace(in[k+len(op):])}, true
		}
	}
	return mediaCond{feature: in}, in != ""
}

func mediaLen(v string) (float32, bool) {
	l, ok := ParseLength(v)
	if !ok {
		return 0, false
	}
	return l.Resolve(0, 16, 16, 0, 0), true
}

func (c mediaCond) eval(env MediaEnv) bool {
	f := c.feature
	cmp := func(have float32) bool {
		want, ok := mediaLen(c.value)
		if !ok {
			return false
		}
		switch {
		case c.op != "":
			switch c.op {
			case ">=":
				return have >= want
			case "<=":
				return have <= want
			case ">":
				return have > want
			case "<":
				return have < want
			}
			return have == want
		case strings.HasPrefix(f, "min-"):
			return have >= want
		case strings.HasPrefix(f, "max-"):
			return have <= want
		}
		return have == want
	}
	switch strings.TrimPrefix(strings.TrimPrefix(f, "min-"), "max-") {
	case "width", "device-width":
		return cmp(env.Width)
	case "height", "device-height":
		return cmp(env.Height)
	case "aspect-ratio":
		return true
	case "color", "resolution":
		return true
	}
	switch f {
	case "prefers-color-scheme":
		if env.Dark {
			return c.value == "dark"
		}
		return c.value == "light"
	case "orientation":
		if env.Height >= env.Width {
			return c.value == "portrait"
		}
		return c.value == "landscape"
	case "hover", "any-hover":
		return c.value == "hover"
	case "pointer", "any-pointer":
		return c.value == "fine"
	case "prefers-reduced-motion":
		return c.value == "no-preference"
	case "prefers-contrast":
		return c.value == "no-preference"
	}
	return false
}

// Eval reports whether the query list matches env.
func EvalMedia(qs []MediaQuery, env MediaEnv) bool {
	for _, q := range qs {
		if q.eval(env) {
			return true
		}
	}
	return false
}

func (q MediaQuery) eval(env MediaEnv) bool {
	r := !q.Bad
	if r {
		switch q.Type {
		case "all", "screen":
		default:
			r = false
		}
	}
	if r {
		for _, c := range q.Conds {
			if !c.eval(env) {
				r = false
				break
			}
		}
	}
	if q.Not {
		if q.Bad {
			return false
		}
		return !r
	}
	return r
}

// Matches evaluates the block's query against env.
func (m *MediaBlock) Matches(env MediaEnv) bool { return EvalMedia(m.Queries, env) }
