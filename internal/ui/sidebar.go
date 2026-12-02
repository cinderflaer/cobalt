package ui

import (
	"context"
	"fmt"
	"image"
	"image/color"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/cinderflaer/cobalt/internal/types"
)

// SidebarCallbacks are invoked by the sidebar in response to user actions.
type SidebarCallbacks struct {
	OnToggleSidebar      func()
	OnBack               func()
	OnForward            func()
	OnReloadOrStop       func()
	OnNavigate           func(input string)
	OnSelectTab          func(index int)
	OnCloseTab           func(index int)
	OnTogglePinTab       func(index int)
	OnNewTab             func()
	OnTogglePoisonDrawer func()
	OnToggleModsDrawer   func()
	OnOpenAbout          func()
}

// SidebarWidget holds persistent widget state for the sidebar.
type SidebarWidget struct {
	imgCache                  *ImageCache
	toggle, back, fwd, reload widget.Clickable
	omnibox                   widget.Editor
	wasFocused                bool
	focusPending              bool
	tiles                     []widget.Clickable
	tileUnpins                []widget.Clickable
	tabList                   widget.List
	tabClicks                 []widget.Clickable
	tabPins                   []widget.Clickable
	tabCloses                 []widget.Clickable
	newTab              widget.Clickable
	poison, mods, about widget.Clickable
	collapsed           widget.Clickable
}

// NewSidebarWidget constructs a sidebar widget backed by imgCache for website favicons.
func NewSidebarWidget(imgCache *ImageCache) *SidebarWidget {
	s := &SidebarWidget{imgCache: imgCache}
	s.omnibox.SingleLine = true
	s.omnibox.Submit = true
	s.tabList.Axis = layout.Vertical
	return s
}

// SyncOmnibox updates the omnibox display text to DisplayHost(rawURL) when unfocused.
func (s *SidebarWidget) SyncOmnibox(rawURL string) {
	if s.wasFocused {
		return
	}
	s.omnibox.SetText(DisplayHost(rawURL))
	s.omnibox.SetCaret(0, 0)
}

// ClearOmniboxFocus resets tracked omnibox focus state (e.g. when the sidebar collapses).
func (s *SidebarWidget) ClearOmniboxFocus() {
	s.wasFocused = false
	s.focusPending = false
}

func fire(f func()) {
	if f != nil {
		f()
	}
}

func dp(gtx layout.Context, v int) int { return gtx.Dp(unit.Dp(v)) }

func label(gtx layout.Context, th *UITheme, sz float32, col color.NRGBA, txt string, weight font.Weight) layout.Dimensions {
	l := material.Label(th.Material, unit.Sp(sz), txt)
	l.Color = col
	l.MaxLines = 1
	l.Truncator = "…"
	l.Font.Weight = weight
	return l.Layout(gtx)
}

// iconButton renders a compact hoverable icon button.
func iconButton(gtx layout.Context, c *widget.Clickable, kind IconKind, sizeDp int, col color.NRGBA) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		side := dp(gtx, 26)
		drawCol := col
		if c.Hovered() && col.A >= 0x80 {
			FillRRect(gtx.Ops, image.Rect(0, 0, side, side), dp(gtx, 6), ColorHoverBright)
			drawCol = ColorIconBright
		}
		icp := dp(gtx, sizeDp)
		off := (side - icp) / 2
		defer op.Offset(image.Pt(off, off)).Push(gtx.Ops).Pop()
		DrawIcon(gtx.Ops, kind, icp, drawCol)
		return layout.Dimensions{Size: image.Pt(side, side)}
	})
}

// LayoutCollapsedToggle renders the floating re-expand button.
func (s *SidebarWidget) LayoutCollapsedToggle(gtx layout.Context, th *UITheme, cb SidebarCallbacks) layout.Dimensions {
	if s.collapsed.Clicked(gtx) {
		fire(cb.OnToggleSidebar)
	}
	side := dp(gtx, 32)
	return s.collapsed.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		bg := ColorTileBg
		iconCol := ColorTextSecondary
		if s.collapsed.Hovered() {
			bg = ColorHoverBright
			iconCol = ColorIconBright
		}
		r := image.Rect(0, 0, side, side)
		FillRRect(gtx.Ops, r, dp(gtx, 8), bg)
		StrokeRRect(gtx.Ops, r, dp(gtx, 8), 1, ColorBorderSoft)
		icp := dp(gtx, 16)
		defer op.Offset(image.Pt((side-icp)/2, (side-icp)/2)).Push(gtx.Ops).Pop()
		DrawIcon(gtx.Ops, IconSidebar, icp, iconCol)
		return layout.Dimensions{Size: image.Pt(side, side)}
	})
}

// Layout renders the whole sidebar.
func (s *SidebarWidget) Layout(gtx layout.Context, th *UITheme, state *BrowserState, poisonStats types.PoisonStats, mods []types.ModInfo, cb SidebarCallbacks) layout.Dimensions {
	w := dp(gtx, SidebarWidthDp)
	h := gtx.Constraints.Max.Y
	gtx.Constraints.Min = image.Pt(w, h)
	gtx.Constraints.Max = image.Pt(w, h)

	// Seamless frosted slate sidebar backdrop (no hard divider; rounded viewport border provides clean framing).
	FillGradientRRect(gtx.Ops, image.Rect(0, 0, w, h), 0, ColorSidebarTop, ColorSidebarBottom)

	tab := state.CurrentTab()

	// Button events.
	if s.toggle.Clicked(gtx) {
		fire(cb.OnToggleSidebar)
	}
	if s.back.Clicked(gtx) && tab.CanGoBack() {
		fire(cb.OnBack)
	}
	if s.fwd.Clicked(gtx) && tab.CanGoForward() {
		fire(cb.OnForward)
	}
	if s.reload.Clicked(gtx) {
		fire(cb.OnReloadOrStop)
	}
	if s.newTab.Clicked(gtx) {
		fire(cb.OnNewTab)
	}
	if s.poison.Clicked(gtx) {
		fire(cb.OnTogglePoisonDrawer)
	}
	if s.mods.Clicked(gtx) {
		fire(cb.OnToggleModsDrawer)
	}
	if s.about.Clicked(gtx) {
		fire(cb.OnOpenAbout)
	}
	for len(s.tiles) < len(state.Tabs) {
		s.tiles = append(s.tiles, widget.Clickable{})
		s.tileUnpins = append(s.tileUnpins, widget.Clickable{})
		s.tabClicks = append(s.tabClicks, widget.Clickable{})
		s.tabPins = append(s.tabPins, widget.Clickable{})
		s.tabCloses = append(s.tabCloses, widget.Clickable{})
	}
	for i, t := range state.Tabs {
		if t == nil {
			continue
		}
		if t.Pinned {
			if s.tileUnpins[i].Clicked(gtx) {
				if cb.OnTogglePinTab != nil {
					cb.OnTogglePinTab(i)
				}
				break
			}
			if s.tiles[i].Clicked(gtx) && cb.OnSelectTab != nil {
				cb.OnSelectTab(i)
			}
		} else {
			if s.tabCloses[i].Clicked(gtx) {
				if cb.OnCloseTab != nil {
					cb.OnCloseTab(i)
				}
				break
			}
			if s.tabPins[i].Clicked(gtx) {
				if cb.OnTogglePinTab != nil {
					cb.OnTogglePinTab(i)
				}
				break
			}
			if s.tabClicks[i].Clicked(gtx) && cb.OnSelectTab != nil {
				cb.OnSelectTab(i)
			}
		}
	}
	// Re-sync slice capacity and current tab after any click callbacks above.
	for len(s.tiles) < len(state.Tabs) {
		s.tiles = append(s.tiles, widget.Clickable{})
		s.tileUnpins = append(s.tileUnpins, widget.Clickable{})
		s.tabClicks = append(s.tabClicks, widget.Clickable{})
		s.tabPins = append(s.tabPins, widget.Clickable{})
		s.tabCloses = append(s.tabCloses, widget.Clickable{})
	}
	tab = state.CurrentTab()
	pinnedIdx := state.PinnedTabIndices()
	unpinnedIdx := state.UnpinnedTabIndices()

	// Compact, always-accessible bottom icon dock (Zen/Arc style, never vanishes on click).
	footerH := dp(gtx, 34)
	inset := layout.Inset{Left: unit.Dp(12), Right: unit.Dp(10), Top: unit.Dp(10), Bottom: unit.Dp(10)}
	sp := func(v int) layout.Spacer { return layout.Spacer{Height: unit.Dp(v)} }

	inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, 0, 9)
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.topRow(gtx, th, tab) }),
			layout.Rigid(sp(10).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.omniboxView(gtx, th, state, tab, cb) }),
			layout.Rigid(sp(10).Layout),
		)
		if len(pinnedIdx) > 0 {
			children = append(children,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.tileGrid(gtx, state, pinnedIdx) }),
				layout.Rigid(sp(12).Layout),
			)
		}
		children = append(children,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return s.tabs(gtx, th, state, unpinnedIdx) }),
			layout.Rigid(sp(6).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = footerH
				gtx.Constraints.Max.Y = footerH
				return s.footer(gtx, th, state, poisonStats, mods, cb)
			}),
		)
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
	return layout.Dimensions{Size: image.Pt(w, h)}
}

func (s *SidebarWidget) topRow(gtx layout.Context, th *UITheme, tab *Tab) layout.Dimensions {
	dis := WithAlpha(ColorTextSecondary, 0x58)
	nrm := WithAlpha(ColorTextPrimary, 0xCC)
	bc, fc := dis, dis
	if tab.CanGoBack() {
		bc = nrm
	}
	if tab.CanGoForward() {
		fc = nrm
	}
	rk := IconReload
	if tab.Page.Loading {
		rk = IconStop
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return iconButton(gtx, &s.toggle, IconSidebar, 16, nrm) }),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 0)}
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return iconButton(gtx, &s.back, IconBack, 15, bc) }),
		layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return iconButton(gtx, &s.fwd, IconForward, 15, fc) }),
		layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return iconButton(gtx, &s.reload, rk, 15, nrm) }),
	)
}

func (s *SidebarWidget) omniboxView(gtx layout.Context, th *UITheme, state *BrowserState, tab *Tab, cb SidebarCallbacks) layout.Dimensions {
	focused := gtx.Focused(&s.omnibox)
	if state.FocusOmniboxPending {
		state.FocusOmniboxPending = false
		gtx.Execute(key.FocusCmd{Tag: &s.omnibox})
		s.omnibox.SetText(EditableOmniboxURL(tab.Page.URL))
		s.omnibox.SetCaret(0, s.omnibox.Len())
		s.wasFocused = true
		s.focusPending = true
		state.OmniboxNeedsSync = false
	} else if focused {
		s.focusPending = false
		if !s.wasFocused {
			s.wasFocused = true
			s.omnibox.SetText(EditableOmniboxURL(tab.Page.URL))
			s.omnibox.SetCaret(0, s.omnibox.Len())
		}
	} else if s.focusPending {
		s.focusPending = false
		s.wasFocused = false
		s.omnibox.SetText(DisplayHost(tab.Page.URL))
		s.omnibox.SetCaret(0, 0)
	} else if s.wasFocused {
		s.wasFocused = false
		s.omnibox.SetText(DisplayHost(tab.Page.URL))
		s.omnibox.SetCaret(0, 0)
	}

	if state.OmniboxNeedsSync {
		state.OmniboxNeedsSync = false
		if !focused && !s.wasFocused {
			s.SyncOmnibox(tab.Page.URL)
		}
	}

	submitted := false
	for {
		ev, ok := s.omnibox.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			query := s.omnibox.Text()
			if cb.OnNavigate != nil {
				cb.OnNavigate(query)
			}
			gtx.Execute(key.FocusCmd{Tag: nil})
			s.wasFocused = false
			s.focusPending = false
			curURL := tab.Page.URL
			if cur := state.CurrentTab(); cur != nil {
				curURL = cur.Page.URL
			}
			s.omnibox.SetText(DisplayHost(curURL))
			s.omnibox.SetCaret(0, 0)
			state.OmniboxNeedsSync = false
			submitted = true
		}
	}

	isFocusedVisual := (focused || s.focusPending) && !submitted
	height := dp(gtx, 34)
	width := gtx.Constraints.Max.X
	rad := dp(gtx, 8)
	r := image.Rect(0, 0, width, height)
	FillRRect(gtx.Ops, r, rad, ColorOmniboxBg)
	border := ColorOmniboxBorder
	strokeW := float32(1)
	if isFocusedVisual {
		border = ColorAccentBright
		strokeW = 1.25
	}
	StrokeRRect(gtx.Ops, r, rad, strokeW, border)
	if tab.Page.Loading {
		pw := int(float32(width-2*rad) * clamp01(tab.LoadProgress, 0.15))
		FillRect(gtx.Ops, image.Rect(rad, height-dp(gtx, 2), rad+pw, height-1), ColorAccentBright)
	}
	gtx.Constraints = layout.Exact(image.Pt(width, height))
	return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
			e := material.Editor(th.Material, &s.omnibox, "Search or URL")
			e.TextSize = unit.Sp(12.5)
			e.Color = ColorTextPrimary
			e.HintColor = ColorTextMuted
			e.SelectionColor = ColorAccentSoft
			return e.Layout(gtx)
		})
	})
}

func clamp01(v, def float32) float32 {
	if v <= 0 {
		return def
	}
	if v > 1 {
		return 1
	}
	return v
}

func (s *SidebarWidget) tileGrid(gtx layout.Context, state *BrowserState, pinnedIdx []int) layout.Dimensions {
	n := len(pinnedIdx)
	if n == 0 {
		return layout.Dimensions{}
	}
	total := gtx.Constraints.Max.X
	gap := dp(gtx, 7)
	tw := (total - 2*gap) / 3
	if tw < dp(gtx, 40) {
		tw = dp(gtx, TileWidthDp)
	}
	tl := dp(gtx, TileHeightDp)
	rad := dp(gtx, 7)
	unpinSide := dp(gtx, 20)
	unpinPad := dp(gtx, 2)
	unpinRad := dp(gtx, 6)
	for i, tabIdx := range pinnedIdx {
		row, colI := i/3, i%3
		x := colI * (tw + gap)
		// Align the right edge of the last column flush with the omnibox & tab pills.
		tileW := tw
		if colI == 2 && total-x > 0 {
			tileW = total - x
		}
		y := row * (tl + gap)
		st := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		tab := state.Tabs[tabIdx]
		active := tabIdx == state.ActiveTab
		hov := s.tiles[tabIdx].Hovered() || s.tileUnpins[tabIdx].Hovered()

		g := gtx
		g.Constraints = layout.Exact(image.Pt(tileW, tl))
		s.tiles[tabIdx].Layout(g, func(gtx layout.Context) layout.Dimensions {
			r := image.Rect(0, 0, tileW, tl)
			bg := ColorTileBg
			borderCol := ColorBorderSoft
			strokeW := float32(1)
			if active {
				bg = ColorActivePill
				if hov {
					bg = ColorHoverBright
				}
				borderCol = ColorAccentBright
				strokeW = 1.5
			} else if hov {
				bg = ColorHoverBright
				borderCol = WithAlpha(ColorOmniboxBorder, 0xCC)
			}
			FillRRect(gtx.Ops, r, rad, bg)
			StrokeRRect(gtx.Ops, r, rad, strokeW, borderCol)

			if s.imgCache != nil {
				if imgOp, imgSz, ok := s.imgCache.GetOrFetchFavicon(context.Background(), tab.Page.FaviconURL, tab.Page.URL); ok {
					favPx := dp(gtx, 20)
					o := op.Offset(image.Pt((tileW-favPx)/2, (tl-favPx)/2)).Push(gtx.Ops)
					DrawFavicon(gtx.Ops, imgOp, imgSz, favPx, dp(gtx, 4))
					o.Pop()
					return layout.Dimensions{Size: r.Size()}
				}
			}

			icp := dp(gtx, 18)
			o := op.Offset(image.Pt((tileW-icp)/2, (tl-icp)/2)).Push(gtx.Ops)
			iconCol := ColorTextSecondary
			if hov || active {
				iconCol = ColorIconBright
			}
			DrawIcon(gtx.Ops, IconGlobe, icp, iconCol)
			o.Pop()
			return layout.Dimensions{Size: r.Size()}
		})

		// Comfortable 20x20dp rounded unpin pill in top-right corner, laid out AFTER s.tiles so it is topmost.
		ug := gtx
		ug.Constraints = layout.Exact(image.Pt(unpinSide, unpinSide))
		uo := op.Offset(image.Pt(tileW-unpinSide-unpinPad, unpinPad)).Push(gtx.Ops)
		s.tileUnpins[tabIdx].Layout(ug, func(gtx layout.Context) layout.Dimensions {
			if hov {
				badgeCol := WithAlpha(ColorSurfaceDeep, 0xCC)
				badgeBorder := ColorBorderSoft
				iconCol := WithAlpha(ColorTextPrimary, 0xD8)
				if s.tileUnpins[tabIdx].Hovered() {
					badgeCol = ColorHoverBright
					badgeBorder = WithAlpha(ColorOmniboxBorder, 0xE8)
					iconCol = ColorIconBright
				}
				pr := image.Rect(0, 0, unpinSide, unpinSide)
				FillRRect(gtx.Ops, pr, unpinRad, badgeCol)
				StrokeRRect(gtx.Ops, pr, unpinRad, 1, badgeBorder)
				icp := dp(gtx, 11)
				o := op.Offset(image.Pt((unpinSide-icp)/2, (unpinSide-icp)/2)).Push(gtx.Ops)
				DrawIcon(gtx.Ops, IconClose, icp, iconCol)
				o.Pop()
			}
			return layout.Dimensions{Size: image.Pt(unpinSide, unpinSide)}
		})
		uo.Pop()
		st.Pop()
	}
	rows := (n + 2) / 3
	return layout.Dimensions{Size: image.Pt(total, rows*tl+(rows-1)*gap)}
}

func (s *SidebarWidget) tabs(gtx layout.Context, th *UITheme, state *BrowserState, unpinnedIdx []int) layout.Dimensions {
	rowH := dp(gtx, 34)
	n := len(unpinnedIdx)
	return s.tabList.List.Layout(gtx, n+1, func(gtx layout.Context, i int) layout.Dimensions {
		if i < n {
			return layout.Inset{Bottom: unit.Dp(3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return s.tabRow(gtx, th, state, unpinnedIdx[i], rowH)
			})
		}
		return layout.Inset{Top: unit.Dp(3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			w := gtx.Constraints.Max.X
			gtx.Constraints = layout.Exact(image.Pt(w, rowH))
			return s.newTab.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				icCol := ColorTextSecondary
				txtCol := ColorTextSecondary
				if s.newTab.Hovered() {
					FillRRect(gtx.Ops, image.Rect(0, 0, w, rowH), dp(gtx, 8), ColorHoverTint)
					icCol = ColorIconBright
					txtCol = ColorTextPrimary
				}
				return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min = image.Point{}
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								slot := dp(gtx, 16)
								icp := dp(gtx, 14)
								off := (slot - icp) / 2
								o := op.Offset(image.Pt(off, off)).Push(gtx.Ops)
								DrawIcon(gtx.Ops, IconPlus, icp, icCol)
								o.Pop()
								return layout.Dimensions{Size: image.Pt(slot, slot)}
							}),
							layout.Rigid(layout.Spacer{Width: unit.Dp(9)}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return label(gtx, th, 12.5, txtCol, "New Tab", font.Normal)
							}),
						)
					})
				})
			})
		})
	})
}

func (s *SidebarWidget) tabRow(gtx layout.Context, th *UITheme, state *BrowserState, i, rowH int) layout.Dimensions {
	w := gtx.Constraints.Max.X
	if w <= 0 || rowH <= 0 {
		return layout.Dimensions{}
	}
	tab := state.Tabs[i]
	active := i == state.ActiveTab
	isWeb := IsWebURL(tab.Page.URL)
	hov := s.tabClicks[i].Hovered() || s.tabCloses[i].Hovered() || (isWeb && s.tabPins[i].Hovered())
	showActions := active || hov

	r := image.Rect(0, 0, w, rowH)
	if active {
		FillRRect(gtx.Ops, r, dp(gtx, 8), ColorActivePill)
		StrokeRRect(gtx.Ops, r, dp(gtx, 8), 1, ColorBorderSoft)
	} else if hov {
		FillRRect(gtx.Ops, r, dp(gtx, 8), ColorHoverTint)
	}
	gtx.Constraints = layout.Exact(image.Pt(w, rowH))

	pillW := dp(gtx, 26)
	pillH := dp(gtx, 24)
	pillY := (rowH - pillH) / 2
	pillRad := dp(gtx, 7)
	pillGap := dp(gtx, 4)
	rightPad := dp(gtx, 5)
	closeX := w - rightPad - pillW
	pinX := closeX - pillGap - pillW

	// Strictly non-overlapping hit columns across [0, w) so tabClicks[i] can NEVER
	// swallow pointer clicks meant for tabPins[i] or tabCloses[i], with zero dead gap.
	leftEnd := closeX
	if isWeb {
		leftEnd = pinX
	}
	if leftEnd < dp(gtx, 40) {
		leftEnd = w
	}

	// Render tab icon + title; keep full width when actions are hidden and clear pills when shown.
	titleW := w - dp(gtx, 8)
	if showActions && leftEnd < titleW {
		titleW = leftEnd
	}
	{
		tg := gtx
		tg.Constraints = layout.Exact(image.Pt(titleW, rowH))
		layout.Inset{Left: unit.Dp(10), Right: unit.Dp(4)}.Layout(tg, func(gtx layout.Context) layout.Dimensions {
			return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min = image.Point{}
				iconCol := ColorTextSecondary
				textCol := ColorTextSecondary
				if active {
					iconCol = WithAlpha(ColorTextPrimary, 0xE6)
					textCol = ColorTextPrimary
				} else if hov {
					iconCol = WithAlpha(ColorTextPrimary, 0xD8)
					textCol = ColorTextPrimary
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return s.layoutTabLeadingIcon(gtx, tab, iconCol)
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(9)}.Layout),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min = image.Point{}
						return label(gtx, th, 12.5, textCol, tab.DisplayTitle(), font.Normal)
					}),
				)
			})
		})
	}

	// Tab-select clickable strictly bounded to [0, leftEnd) x [0, rowH).
	{
		g := gtx
		g.Constraints = layout.Exact(image.Pt(leftEnd, rowH))
		s.tabClicks[i].Layout(g, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(leftEnd, rowH)}
		})
	}

	drawActionPill := func(gtx layout.Context, c *widget.Clickable, kind IconKind, iconDp int) {
		bg := WithAlpha(ColorSurfaceDeep, 0xCC)
		borderCol := ColorBorderSoft
		icCol := WithAlpha(ColorTextPrimary, 0xD8)
		if c.Hovered() {
			bg = ColorHoverBright
			borderCol = WithAlpha(ColorOmniboxBorder, 0xE8)
			icCol = ColorIconBright
		}
		o := op.Offset(image.Pt(0, pillY)).Push(gtx.Ops)
		pr := image.Rect(0, 0, pillW, pillH)
		FillRRect(gtx.Ops, pr, pillRad, bg)
		StrokeRRect(gtx.Ops, pr, pillRad, 1, borderCol)
		icp := dp(gtx, iconDp)
		io := op.Offset(image.Pt((pillW-icp)/2, (pillH-icp)/2)).Push(gtx.Ops)
		DrawIcon(gtx.Ops, kind, icp, icCol)
		io.Pop()
		o.Pop()
	}

	// Pin rounded pill (26x24dp) for web tabs: non-overlapping hit zone [pinX, closeX) x [0, rowH).
	if isWeb && pinX >= leftEnd && closeX > pinX {
		hitW := closeX - pinX
		pg := gtx
		pg.Constraints = layout.Exact(image.Pt(hitW, rowH))
		pst := op.Offset(image.Pt(pinX, 0)).Push(gtx.Ops)
		s.tabPins[i].Layout(pg, func(gtx layout.Context) layout.Dimensions {
			if showActions {
				drawActionPill(gtx, &s.tabPins[i], IconPin, 13)
			}
			return layout.Dimensions{Size: image.Pt(hitW, rowH)}
		})
		pst.Pop()
	}

	// Close × rounded pill (26x24dp): non-overlapping hit zone [closeX, w) x [0, rowH).
	if closeX >= leftEnd && w > closeX {
		hitW := w - closeX
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(hitW, rowH))
		cst := op.Offset(image.Pt(closeX, 0)).Push(gtx.Ops)
		s.tabCloses[i].Layout(cg, func(gtx layout.Context) layout.Dimensions {
			if showActions {
				drawActionPill(gtx, &s.tabCloses[i], IconClose, 13)
			}
			return layout.Dimensions{Size: image.Pt(hitW, rowH)}
		})
		cst.Pop()
	}
	return layout.Dimensions{Size: image.Pt(w, rowH)}
}

func (s *SidebarWidget) layoutTabLeadingIcon(gtx layout.Context, tab *Tab, fallbackCol color.NRGBA) layout.Dimensions {
	slot := dp(gtx, 16)
	if tab != nil && tab.Route() == RouteWeb && s.imgCache != nil {
		if imgOp, imgSz, ok := s.imgCache.GetOrFetchFavicon(context.Background(), tab.Page.FaviconURL, tab.Page.URL); ok {
			DrawFavicon(gtx.Ops, imgOp, imgSz, slot, dp(gtx, 3))
			return layout.Dimensions{Size: image.Pt(slot, slot)}
		}
	}
	icp := dp(gtx, 14)
	off := (slot - icp) / 2
	o := op.Offset(image.Pt(off, off)).Push(gtx.Ops)
	DrawIcon(gtx.Ops, TabIcon(tab), icp, fallbackCol)
	o.Pop()
	return layout.Dimensions{Size: image.Pt(slot, slot)}
}

func formatCompactSpeed(timings types.PageTimings) string {
	if timings.TotalMs <= 0 {
		return "FF 133"
	}
	if timings.TotalMs < 1.0 {
		return fmt.Sprintf("%.2f ms", timings.TotalMs)
	}
	if timings.TotalMs < 10.0 {
		return fmt.Sprintf("%.1f ms", timings.TotalMs)
	}
	return fmt.Sprintf("%.0f ms", timings.TotalMs)
}

func (s *SidebarWidget) footer(gtx layout.Context, th *UITheme, state *BrowserState, ps types.PoisonStats, mods []types.ModInfo, cb SidebarCallbacks) layout.Dimensions {
	if gtx.Constraints.Max.X <= 0 || gtx.Constraints.Max.Y <= 0 {
		return layout.Dimensions{}
	}
	tab := state.CurrentTab()
	poisonActive := state.ActiveDrawer == DrawerPoison || (tab != nil && tab.Route() == RoutePoison)
	modsActive := state.ActiveDrawer == DrawerMods || (tab != nil && tab.Route() == RouteMods)
	aboutActive := tab != nil && tab.Route() == RouteAbout

	btnH := dp(gtx, 32)
	if btnH > gtx.Constraints.Max.Y {
		btnH = gtx.Constraints.Max.Y
	}
	iconBtnW := dp(gtx, 34)
	rad := dp(gtx, 8)
	mutedIcon := WithAlpha(ColorTextSecondary, 0xBA)

	dockIconBtn := func(c *widget.Clickable, kind IconKind, isActive bool, accentCol color.NRGBA, statusDot bool) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			w := iconBtnW
			if w > gtx.Constraints.Max.X {
				w = gtx.Constraints.Max.X
			}
			gtx.Constraints = layout.Exact(image.Pt(w, btnH))
			return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				r := image.Rect(0, 0, w, btnH)
				icCol := mutedIcon
				if c.Hovered() {
					FillRRect(gtx.Ops, r, rad, ColorHoverBright)
					icCol = ColorIconBright
					if isActive {
						StrokeRRect(gtx.Ops, r, rad, 1, WithAlpha(accentCol, 0x80))
						icCol = accentCol
					}
				} else if isActive {
					FillRRect(gtx.Ops, r, rad, ColorActivePill)
					StrokeRRect(gtx.Ops, r, rad, 1, WithAlpha(accentCol, 0x70))
					icCol = accentCol
				}

				icp := dp(gtx, 16)
				ox := (w - icp) / 2
				oy := (btnH - icp) / 2
				o := op.Offset(image.Pt(ox, oy)).Push(gtx.Ops)
				DrawIcon(gtx.Ops, kind, icp, icCol)
				o.Pop()

				if statusDot {
					dotSz := dp(gtx, 5)
					if dotSz < 4 {
						dotSz = 4
					}
					dx := ox + icp - dp(gtx, 2)
					dy := oy - dp(gtx, 1)
					if dy < dp(gtx, 3) {
						dy = dp(gtx, 3)
					}
					FillRRect(gtx.Ops, image.Rect(dx, dy, dx+dotSz, dy+dotSz), dotSz/2, ColorCyan)
				}
				return layout.Dimensions{Size: image.Pt(w, btnH)}
			})
		}
	}

	speedText := formatCompactSpeed(state.LastTimings)
	aboutBtn := func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.Y = btnH
		gtx.Constraints.Max.Y = btnH
		showText := gtx.Constraints.Max.X >= dp(gtx, 56)
		return s.about.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			icCol := mutedIcon
			txtCol := mutedIcon
			if s.about.Hovered() {
				icCol = ColorIconBright
				txtCol = ColorIconBright
			} else if aboutActive {
				icCol = ColorAccentBright
				txtCol = ColorTextPrimary
			}

			m := op.Record(gtx.Ops)
			dims := layout.Inset{Left: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min = image.Point{}
					if !showText {
						return LayoutIcon(gtx, IconSpeed, 14, icCol)
					}
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return LayoutIcon(gtx, IconSpeed, 13, icCol)
						}),
						layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, 11, txtCol, speedText, font.Medium)
						}),
					)
				})
			})
			call := m.Stop()

			r := image.Rect(0, 0, dims.Size.X, btnH)
			if s.about.Hovered() {
				FillRRect(gtx.Ops, r, rad, ColorHoverBright)
				if aboutActive {
					StrokeRRect(gtx.Ops, r, rad, 1, WithAlpha(ColorAccentBright, 0x80))
				}
			} else if aboutActive {
				FillRRect(gtx.Ops, r, rad, ColorActivePill)
				StrokeRRect(gtx.Ops, r, rad, 1, WithAlpha(ColorAccentBright, 0x70))
			}
			call.Add(gtx.Ops)
			return layout.Dimensions{Size: image.Pt(dims.Size.X, btnH)}
		})
	}

	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(dockIconBtn(&s.poison, IconPoison, poisonActive, ColorCyan, ps.Enabled)),
		layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
		layout.Rigid(dockIconBtn(&s.mods, IconMods, modsActive, ColorAccentBright, false)),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, btnH)}
		}),
		layout.Rigid(aboutBtn),
	)
}

var _ = text.Start
