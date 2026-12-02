package layout

// Fast, allocation-free text measurement based on a Helvetica-like advance
// width table (per 1000 em) for printable ASCII.

var propWidths = [95]uint16{
	// space ! " # $ % & ' ( ) * + , - . /
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	// 0-9
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556,
	// : ; < = > ? @
	278, 278, 584, 584, 584, 556, 1015,
	// A-Z
	667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611,
	// [ \ ] ^ _ `
	278, 278, 278, 469, 556, 333,
	// a-z
	556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500,
	// { | } ~
	334, 260, 334, 584,
}

const (
	monoAdvance = 0.6
	boldFactor  = 1.06
)

// runeEm returns the advance of r in thousandths of an em (proportional) .
func runeEm(r rune) float32 {
	switch {
	case r >= 32 && r < 127:
		return float32(propWidths[r-32])
	case r == '\t':
		return 4 * 278
	case r < 32:
		return 0
	case r >= 0x2E80 && r < 0xA000, r >= 0xAC00 && r < 0xD7B0, r >= 0xF900 && r < 0xFB00, r >= 0xFF00 && r < 0xFFF0, r >= 0x1F300 && r < 0x1FB00:
		return 1000
	case r < 0x250:
		return 556
	}
	return 600
}

// measure returns the pixel width of s at font size fs.
func measure(s string, fs float32, bold, mono bool) float32 {
	var sum float32
	if mono {
		n := 0
		for _, r := range s {
			if r >= 0x2E80 {
				n += 2
			} else if r == '\t' {
				n += 4
			} else {
				n++
			}
		}
		return float32(n) * monoAdvance * fs
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 0x80 {
			// slow path for non-ASCII remainder
			for _, r := range s[i:] {
				sum += runeEm(r)
			}
			break
		}
		if b >= 32 && b < 127 {
			sum += float32(propWidths[b-32])
		} else if b == '\t' {
			sum += 4 * 278
		}
	}
	w := sum * fs / 1000
	if bold {
		w *= boldFactor
	}
	return w
}

func isWS(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' }

func isBlank(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isWS(s[i]) {
			return false
		}
	}
	return true
}

// spaceWidth is the advance of a single space.
func spaceWidth(fs float32, bold, mono bool) float32 {
	if mono {
		return monoAdvance * fs
	}
	w := fs * 278 / 1000
	if bold {
		w *= boldFactor
	}
	return w
}
