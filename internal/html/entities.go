package html

import (
	"strings"
	"unicode/utf8"
)

var namedEntities = map[string]string{
	"amp": "&", "lt": "<", "gt": ">", "quot": "\"", "apos": "'", "nbsp": "\u00a0",
	"mdash": "—", "ndash": "–", "copy": "©", "reg": "®", "trade": "™", "hellip": "…",
	"laquo": "«", "raquo": "»", "lsquo": "‘", "rsquo": "’", "ldquo": "“", "rdquo": "”",
	"bull": "•", "middot": "·", "times": "×", "divide": "÷", "euro": "€", "pound": "£",
	"yen": "¥", "cent": "¢", "deg": "°", "plusmn": "±", "larr": "←", "rarr": "→",
	"uarr": "↑", "darr": "↓", "sect": "§", "para": "¶", "shy": "\u00ad", "ensp": "\u2002",
	"emsp": "\u2003", "thinsp": "\u2009", "zwnj": "\u200c", "zwj": "\u200d", "harr": "↔",
	"check": "✓", "hearts": "♥", "frac12": "½", "frac14": "¼", "frac34": "¾",
	"sup2": "²", "sup3": "³", "micro": "µ", "iexcl": "¡", "iquest": "¿", "sbquo": "‚",
	"bdquo": "„", "dagger": "†", "permil": "‰", "lsaquo": "‹", "rsaquo": "›",
}

// legacy entities that are recognised without a trailing semicolon.
var legacyEntities = map[string]bool{"amp": true, "lt": true, "gt": true, "quot": true, "nbsp": true, "copy": true, "reg": true}

// decodeEntities expands character references in s. Callers should skip it
// when s contains no '&'.
func decodeEntities(s string, inAttr bool) string {
	i := strings.IndexByte(s, '&')
	if i < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for {
		sb.WriteString(s[:i])
		s = s[i:]
		n, rep := decodeOne(s, inAttr)
		if n == 0 {
			sb.WriteByte('&')
			s = s[1:]
		} else {
			sb.WriteString(rep)
			s = s[n:]
		}
		i = strings.IndexByte(s, '&')
		if i < 0 {
			sb.WriteString(s)
			return sb.String()
		}
	}
}

// decodeOne decodes the reference at s[0]=='&'; returns consumed length (0 = literal).
func decodeOne(s string, inAttr bool) (int, string) {
	if len(s) < 2 {
		return 0, ""
	}
	if s[1] == '#' {
		j := 2
		base := 10
		if j < len(s) && (s[j] == 'x' || s[j] == 'X') {
			base = 16
			j++
		}
		start := j
		var v uint32
		over := false
		for j < len(s) {
			c := s[j]
			var d uint32
			switch {
			case c >= '0' && c <= '9':
				d = uint32(c - '0')
			case base == 16 && c >= 'a' && c <= 'f':
				d = uint32(c-'a') + 10
			case base == 16 && c >= 'A' && c <= 'F':
				d = uint32(c-'A') + 10
			default:
				d = 99
			}
			if d == 99 {
				break
			}
			if v < 0x110000 {
				v = v*uint32(base) + d
			} else {
				over = true
			}
			j++
		}
		if j == start {
			return 0, ""
		}
		if j < len(s) && s[j] == ';' {
			j++
		}
		r := rune(v)
		if over || v == 0 || v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
			r = utf8.RuneError
		} else if v >= 0x80 && v <= 0x9F {
			r = cp1252[v-0x80]
		}
		return j, string(r)
	}
	j := 1
	for j < len(s) && j < 33 && isAlnum(s[j]) {
		j++
	}
	name := s[1:j]
	if name == "" {
		return 0, ""
	}
	if j < len(s) && s[j] == ';' {
		if rep, ok := namedEntities[name]; ok {
			return j + 1, rep
		}
	}
	// no semicolon: try legacy prefixes
	if !inAttr || j >= len(s) || (s[j] != '=' && !isAlnum(s[j])) {
		for k := len(name); k >= 2; k-- {
			if legacyEntities[name[:k]] {
				if inAttr && k < len(name) {
					return 0, ""
				}
				return 1 + k, namedEntities[name[:k]]
			}
		}
	}
	return 0, ""
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

var cp1252 = [32]rune{
	0x20AC, 0x81, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x8D, 0x017D, 0x8F,
	0x90, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x9D, 0x017E, 0x0178,
}
