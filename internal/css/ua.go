package css

import "sync"

const uaCSS = `
html { display: block; font-size: 16px; line-height: 1.45; color: #1a1a1a; background-color: #ffffff; }
body { display: block; margin: 8px; font-size: 16px; line-height: 1.45; color: #1a1a1a; background-color: #ffffff; }
head, script, style, title, meta, link, base, template, noscript, area, param, source, track, [hidden] { display: none; }
div, header, footer, nav, main, section, article, aside, figure, figcaption, hgroup, address, search, details, summary, dl, dt, form, fieldset, legend, menu, center { display: block; }
address { font-style: italic; }
center { text-align: center; }
summary { display: list-item; }
figure { margin: 16px 40px; }
dd { display: block; margin-left: 40px; }
dl { margin: 16px 0; }
p { display: block; margin: 16px 0; }
h1, h2, h3, h4, h5, h6 { display: block; font-weight: 700; line-height: 1.25; }
h1 { font-size: 32px; margin: 21px 0; }
h2 { font-size: 24px; margin: 20px 0; }
h3 { font-size: 19px; margin: 18px 0; }
h4 { font-size: 16px; margin: 21px 0; }
h5 { font-size: 14px; margin: 22px 0; }
h6 { font-size: 12px; margin: 25px 0; }
a { color: #0060df; text-decoration: underline; }
a:not([href]) { color: inherit; text-decoration: none; }
ul, ol, menu { display: block; margin: 16px 0; padding-left: 32px; }
ul { list-style-type: disc; }
ol { list-style-type: decimal; }
ul ul, ol ul { list-style-type: circle; margin: 0; }
ul ul ul, ol ul ul, ul ol ul, ol ol ul { list-style-type: square; }
ol ol, ul ol { margin: 0; }
li { display: list-item; }
table { display: table; border-spacing: 2px; }
thead, tbody, tfoot { display: table-row-group; }
tr { display: table-row; }
td, th { display: table-cell; padding: 1px; }
th { font-weight: 700; text-align: center; }
caption { display: block; text-align: center; }
pre { display: block; font-family: monospace; font-size: 13px; white-space: pre; margin: 16px 0; padding: 8px; background-color: #f5f5f5; }
code, kbd, samp, tt { font-family: monospace; font-size: 13px; }
blockquote { display: block; margin: 16px 40px; padding-left: 12px; border-left: 3px solid #cccccc; }
hr { display: block; margin: 8px 0; border-top: 1px solid #cccccc; height: 0; }
img { display: inline-block; }
form { margin-top: 0; }
input, button, textarea, select { display: inline-block; font-size: 13px; }
textarea { white-space: pre-wrap; font-family: monospace; }
strong, b { font-weight: 700; }
em, i, cite, dfn, var { font-style: italic; }
u, ins { text-decoration: underline; }
s, strike, del { text-decoration: line-through; }
small { font-size: 13px; }
sub, sup { font-size: 13px; }
mark { background-color: #ffff00; color: #000000; }
`

var (
	uaOnce  sync.Once
	uaSheet *Stylesheet
	uaIndex *RuleIndex
)

// DefaultUASheet returns the built-in Firefox-like user-agent stylesheet.
func DefaultUASheet() *Stylesheet {
	uaOnce.Do(func() {
		uaSheet = ParseStylesheet([]byte(uaCSS))
		uaIndex = NewRuleIndex(0, 0, false)
		uaIndex.AddSheet(uaSheet, true)
	})
	return uaSheet
}

func defaultUAIndex() *RuleIndex {
	DefaultUASheet()
	return uaIndex
}
