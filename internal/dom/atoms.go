package dom

// TagAtom is a compact uint16 identifier for interned HTML5 tag names.
// Standard tags compare with a single integer instruction instead of string comparisons.
type TagAtom uint16

const (
	TagUnknown TagAtom = iota
	// Document metadata & root
	TagHTML
	TagHead
	TagBody
	TagTitle
	TagBase
	TagLink
	TagMeta
	TagStyle
	TagScript
	TagNoscript
	TagTemplate

	// Sectioning & headings
	TagHeader
	TagFooter
	TagNav
	TagMain
	TagSection
	TagArticle
	TagAside
	TagH1
	TagH2
	TagH3
	TagH4
	TagH5
	TagH6
	TagHgroup
	TagAddress
	TagSearch

	// Grouping content
	TagP
	TagHr
	TagPre
	TagBlockquote
	TagOl
	TagUl
	TagMenu
	TagLi
	TagDl
	TagDt
	TagDd
	TagFigure
	TagFigcaption
	TagDiv

	// Text-level semantics
	TagA
	TagEm
	TagStrong
	TagSmall
	TagS
	TagCite
	TagQ
	TagDfn
	TagAbbr
	TagRuby
	TagRt
	TagRp
	TagData
	TagTime
	TagCode
	TagVar
	TagSamp
	TagKbd
	TagSub
	TagSup
	TagI
	TagB
	TagU
	TagMark
	TagBdi
	TagBdo
	TagSpan
	TagBr
	TagWbr
	TagIns
	TagDel

	// Embedded content
	TagPicture
	TagSource
	TagImg
	TagIframe
	TagEmbed
	TagObject
	TagParam
	TagVideo
	TagAudio
	TagTrack
	TagMap
	TagArea
	TagSvg
	TagMath
	TagCanvas

	// Tabular data
	TagTable
	TagCaption
	TagColgroup
	TagCol
	TagTbody
	TagThead
	TagTfoot
	TagTr
	TagTd
	TagTh

	// Forms
	TagForm
	TagLabel
	TagInput
	TagButton
	TagSelect
	TagDatalist
	TagOptgroup
	TagOption
	TagTextarea
	TagOutput
	TagProgress
	TagMeter
	TagFieldset
	TagLegend

	// Interactive
	TagDetails
	TagSummary
	TagDialog

	// Legacy / deprecated commonly encountered in the wild
	TagCenter
	TagFont
	TagStrike
	TagTt
	TagBig
	TagFrameset
	TagFrame
	TagNoframes
	TagNoembed
	TagXmp
	TagMarquee

	tagAtomCount
)

var tagAtomNames = [tagAtomCount]string{
	TagUnknown:    "",
	TagHTML:       "html",
	TagHead:       "head",
	TagBody:       "body",
	TagTitle:      "title",
	TagBase:       "base",
	TagLink:       "link",
	TagMeta:       "meta",
	TagStyle:      "style",
	TagScript:     "script",
	TagNoscript:   "noscript",
	TagTemplate:   "template",
	TagHeader:     "header",
	TagFooter:     "footer",
	TagNav:        "nav",
	TagMain:       "main",
	TagSection:    "section",
	TagArticle:    "article",
	TagAside:      "aside",
	TagH1:         "h1",
	TagH2:         "h2",
	TagH3:         "h3",
	TagH4:         "h4",
	TagH5:         "h5",
	TagH6:         "h6",
	TagHgroup:     "hgroup",
	TagAddress:    "address",
	TagSearch:     "search",
	TagP:          "p",
	TagHr:         "hr",
	TagPre:        "pre",
	TagBlockquote: "blockquote",
	TagOl:         "ol",
	TagUl:         "ul",
	TagMenu:       "menu",
	TagLi:         "li",
	TagDl:         "dl",
	TagDt:         "dt",
	TagDd:         "dd",
	TagFigure:     "figure",
	TagFigcaption: "figcaption",
	TagDiv:        "div",
	TagA:          "a",
	TagEm:         "em",
	TagStrong:     "strong",
	TagSmall:      "small",
	TagS:          "s",
	TagCite:       "cite",
	TagQ:          "q",
	TagDfn:        "dfn",
	TagAbbr:       "abbr",
	TagRuby:       "ruby",
	TagRt:         "rt",
	TagRp:         "rp",
	TagData:       "data",
	TagTime:       "time",
	TagCode:       "code",
	TagVar:        "var",
	TagSamp:       "samp",
	TagKbd:        "kbd",
	TagSub:        "sub",
	TagSup:        "sup",
	TagI:          "i",
	TagB:          "b",
	TagU:          "u",
	TagMark:       "mark",
	TagBdi:        "bdi",
	TagBdo:        "bdo",
	TagSpan:       "span",
	TagBr:         "br",
	TagWbr:        "wbr",
	TagIns:        "ins",
	TagDel:        "del",
	TagPicture:    "picture",
	TagSource:     "source",
	TagImg:        "img",
	TagIframe:     "iframe",
	TagEmbed:      "embed",
	TagObject:     "object",
	TagParam:      "param",
	TagVideo:      "video",
	TagAudio:      "audio",
	TagTrack:      "track",
	TagMap:        "map",
	TagArea:       "area",
	TagSvg:        "svg",
	TagMath:       "math",
	TagCanvas:     "canvas",
	TagTable:      "table",
	TagCaption:    "caption",
	TagColgroup:   "colgroup",
	TagCol:        "col",
	TagTbody:      "tbody",
	TagThead:      "thead",
	TagTfoot:      "tfoot",
	TagTr:         "tr",
	TagTd:         "td",
	TagTh:         "th",
	TagForm:       "form",
	TagLabel:      "label",
	TagInput:      "input",
	TagButton:     "button",
	TagSelect:     "select",
	TagDatalist:   "datalist",
	TagOptgroup:   "optgroup",
	TagOption:     "option",
	TagTextarea:   "textarea",
	TagOutput:     "output",
	TagProgress:   "progress",
	TagMeter:      "meter",
	TagFieldset:   "fieldset",
	TagLegend:     "legend",
	TagDetails:    "details",
	TagSummary:    "summary",
	TagDialog:     "dialog",
	TagCenter:     "center",
	TagFont:       "font",
	TagStrike:     "strike",
	TagTt:         "tt",
	TagBig:        "big",
	TagFrameset:   "frameset",
	TagFrame:      "frame",
	TagNoframes:   "noframes",
	TagNoembed:    "noembed",
	TagXmp:        "xmp",
	TagMarquee:    "marquee",
}

// tagLookupTable maps lowercase tag name to TagAtom.
var tagLookupTable map[string]TagAtom

// tagBuckets indexes atoms by length (1..10) and first lowercase letter for zero-alloc []byte lookup.
var tagBuckets [11][26][]TagAtom

func init() {
	tagLookupTable = make(map[string]TagAtom, int(tagAtomCount))
	for atom := TagAtom(1); atom < tagAtomCount; atom++ {
		name := tagAtomNames[atom]
		if name == "" {
			continue
		}
		tagLookupTable[name] = atom
		n := len(name)
		if n > 0 && n < len(tagBuckets) {
			c := name[0] - 'a'
			if c < 26 {
				tagBuckets[n][c] = append(tagBuckets[n][c], atom)
			}
		}
	}
}

// String returns the canonical lowercase tag name for a TagAtom.
func (a TagAtom) String() string {
	if a < tagAtomCount {
		return tagAtomNames[a]
	}
	return ""
}

// LookupTag resolves a tag name (ASCII case-insensitive) to a TagAtom.
func LookupTag(name string) TagAtom {
	n := len(name)
	if n == 0 || n >= len(tagBuckets) {
		return TagUnknown
	}
	c0 := lowerASCII(name[0])
	if c0 < 'a' || c0 > 'z' {
		return TagUnknown
	}
	for _, atom := range tagBuckets[n][c0-'a'] {
		if equalFoldASCIIString(tagAtomNames[atom], name) {
			return atom
		}
	}
	return TagUnknown
}

// LookupTagBytes resolves a byte slice tag name (ASCII case-insensitive) to a TagAtom
// with zero heap allocations.
func LookupTagBytes(b []byte) TagAtom {
	n := len(b)
	if n == 0 || n >= len(tagBuckets) {
		return TagUnknown
	}
	c0 := lowerASCII(b[0])
	if c0 < 'a' || c0 > 'z' {
		return TagUnknown
	}
	for _, atom := range tagBuckets[n][c0-'a'] {
		if equalFoldASCIIBytes(tagAtomNames[atom], b) {
			return atom
		}
	}
	return TagUnknown
}

// IsVoidTag reports whether the HTML5 element is a void element (no closing tag / no children).
func IsVoidTag(a TagAtom) bool {
	switch a {
	case TagArea, TagBase, TagBr, TagCol, TagEmbed, TagHr, TagImg,
		TagInput, TagLink, TagMeta, TagParam, TagSource, TagTrack, TagWbr:
		return true
	default:
		return false
	}
}

// IsRawTextTag reports whether the HTML5 element's contents are parsed as raw text / RCDATA.
func IsRawTextTag(a TagAtom) bool {
	switch a {
	case TagScript, TagStyle, TagTextarea, TagTitle, TagXmp, TagNoembed, TagNoframes, TagIframe:
		return true
	default:
		return false
	}
}

// IsHeadingTag reports whether a is h1..h6.
func IsHeadingTag(a TagAtom) bool {
	return a >= TagH1 && a <= TagH6
}

// IsHiddenTag reports whether the tag's content is non-visual metadata/script/style.
func IsHiddenTag(a TagAtom) bool {
	switch a {
	case TagHead, TagTitle, TagBase, TagLink, TagMeta, TagStyle, TagScript, TagTemplate, TagParam, TagSource, TagTrack:
		return true
	default:
		return false
	}
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// lowerASCIIString returns s lowercased without allocating if already lowercase.
func lowerASCIIString(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			buf := make([]byte, len(s))
			copy(buf, s[:i])
			for j := i; j < len(s); j++ {
				buf[j] = lowerASCII(s[j])
			}
			return string(buf)
		}
	}
	return s
}

func equalFoldASCIIString(lowerTarget, s string) bool {
	if len(lowerTarget) != len(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if lowerTarget[i] != lowerASCII(s[i]) {
			return false
		}
	}
	return true
}

func equalFoldASCIIBytes(lowerTarget string, b []byte) bool {
	if len(lowerTarget) != len(b) {
		return false
	}
	for i := 0; i < len(b); i++ {
		if lowerTarget[i] != lowerASCII(b[i]) {
			return false
		}
	}
	return true
}
