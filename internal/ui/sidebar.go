package ui

import (
	"context"
	"fmt"
	"image"
	"image/color"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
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
	newTab                    widget.Clickable
	poison, mods, about       widget.Clickable
	footerTag                 int
	footerZoneHover           bool
	collapsed                 widget.Clickable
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
		if c.Hovered() {
			FillRRect(gtx.Ops, image.Rect(0, 0, side, side), dp(gtx, 6), ColorHoverTint)
		}
		icp := dp(gtx, sizeDp)
		off := (side - icp) / 2
		defer op.Offset(image.Pt(off, off)).Push(gtx.Ops).Pop()
		DrawIcon(gtx.Ops, kind, icp, col)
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
		if s.collapsed.Hovered() {
			bg = ColorHoverTint
		}
		r := image.Rect(0, 0, side, side)
		FillRRect(gtx.Ops, r, dp(gtx, 8), bg)
		StrokeRRect(gtx.Ops, r, dp(gtx, 8), 1, ColorBorderSoft)
		icp := dp(gtx, 16)
		defer op.Offset(image.Pt((side-icp)/2, (side-icp)/2)).Push(gtx.Ops).Pop()
		DrawIcon(gtx.Ops, IconSidebar, icp, ColorTextSecondary)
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

	// Footer hover zone events (strictly hidden unless pointer enters the bottom reveal zone or a drawer is open).
	footerH := dp(gtx, 120)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.footerTag, Kinds: pointer.Enter | pointer.Leave | pointer.Move})
		if !ok {
			break
		}
		if pe, ok := ev.(pointer.Event); ok {
			switch pe.Kind {
			case pointer.Enter, pointer.Move:
				s.footerZoneHover = true
			case pointer.Leave, pointer.Cancel:
				s.footerZoneHover = false
			}
		}
	}
	state.SetFooterHover(s.footerZoneHover || s.poison.Hovered() || s.mods.Hovered() || s.about.Hovered())
	{
		area := clip.Rect(image.Rect(0, h-footerH, w, h)).Push(gtx.Ops)
		event.Op(gtx.Ops, &s.footerTag)
		area.Pop()
	}

	inset := layout.Inset{Left: unit.Dp(12), Right: unit.Dp(10), Top: unit.Dp(10), Bottom: unit.Dp(10)}

	showFooter := state.ShouldShowFooter()
	sp := func(v int) layout.Spacer { return layout.Spacer{Height: unit.Dp(v)} }

	inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, 0, 8)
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
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = footerH
				gtx.Constraints.Max.Y = footerH
				if !showFooter {
					return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, footerH)}
				}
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
	unpinSide := dp(gtx, 16)
	unpinPad := dp(gtx, 2)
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
				borderCol = ColorAccentBright
				strokeW = 1.5
			} else if hov {
				bg = ColorHoverTint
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
			DrawIcon(gtx.Ops, IconGlobe, icp, ColorTextSecondary)
			o.Pop()
			return layout.Dimensions{Size: r.Size()}
		})

		// Subtle hover unpin badge in top-right corner of the tile.
		ug := gtx
		ug.Constraints = layout.Exact(image.Pt(unpinSide, unpinSide))
		uo := op.Offset(image.Pt(tileW-unpinSide-unpinPad, unpinPad)).Push(gtx.Ops)
		s.tileUnpins[tabIdx].Layout(ug, func(gtx layout.Context) layout.Dimensions {
			if hov {
				badgeCol := WithAlpha(ColorSurfaceDeep, 0xD8)
				iconCol := ColorTextSecondary
				if s.tileUnpins[tabIdx].Hovered() {
					badgeCol = WithAlpha(ColorWindowBg, 0xF2)
					iconCol = ColorTextPrimary
				}
				FillRRect(gtx.Ops, image.Rect(0, 0, unpinSide, unpinSide), unpinSide/2, badgeCol)
				icp := dp(gtx, 9)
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
				if s.newTab.Hovered() {
					FillRRect(gtx.Ops, image.Rect(0, 0, w, rowH), dp(gtx, 8), ColorHoverTint)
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
								DrawIcon(gtx.Ops, IconPlus, icp, ColorTextSecondary)
								o.Pop()
								return layout.Dimensions{Size: image.Pt(slot, slot)}
							}),
							layout.Rigid(layout.Spacer{Width: unit.Dp(9)}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return label(gtx, th, 12.5, ColorTextSecondary, "New Tab", font.Normal)
							}),
						)
					})
				})
			})
		})
	})
}

func (s *SidebarWidget) tabRow(gtx layout.Context, th *UITheme, state *BrowserState, i, rowH int) layout.Dimensions {
	tab := state.Tabs[i]
	active := i == state.ActiveTab
	w := gtx.Constraints.Max.X
	isWeb := IsWebURL(tab.Page.URL)
	hov := s.tabClicks[i].Hovered() || s.tabCloses[i].Hovered() || (isWeb && s.tabPins[i].Hovered())
	r := image.Rect(0, 0, w, rowH)
	if active {
		FillRRect(gtx.Ops, r, dp(gtx, 8), ColorActivePill)
		StrokeRRect(gtx.Ops, r, dp(gtx, 8), 1, ColorBorderSoft)
	} else if hov {
		FillRRect(gtx.Ops, r, dp(gtx, 8), ColorHoverTint)
	}
	gtx.Constraints = layout.Exact(image.Pt(w, rowH))

	btnSide := dp(gtx, 24)
	btnY := (rowH - btnSide) / 2
	btnGap := dp(gtx, 2)
	rightPad := dp(gtx, 4)
	closeX := w - rightPad - btnSide
	pinX := closeX - btnGap - btnSide
	btnRad := dp(gtx, 6)
	showActions := hov

	// Title/click area.
	contentW := w - dp(gtx, 8)
	if showActions {
		if isWeb {
			contentW = pinX - dp(gtx, 2)
		} else {
			contentW = closeX - dp(gtx, 2)
		}
	}
	if contentW < dp(gtx, 40) {
		contentW = w
	}
	g := gtx
	g.Constraints = layout.Exact(image.Pt(contentW, rowH))
	s.tabClicks[i].Layout(g, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min = image.Point{}
				iconCol := ColorTextSecondary
				textCol := ColorTextSecondary
				if active {
					iconCol = WithAlpha(ColorTextPrimary, 0xDF)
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
	})

	// Comfortable 24x24dp pin button for web tabs (revealed on hover, next to close button).
	if isWeb {
		pg := gtx
		pg.Constraints = layout.Exact(image.Pt(btnSide, btnSide))
		pst := op.Offset(image.Pt(pinX, btnY)).Push(gtx.Ops)
		s.tabPins[i].Layout(pg, func(gtx layout.Context) layout.Dimensions {
			if showActions {
				c := ColorTextSecondary
				if s.tabPins[i].Hovered() {
					FillRRect(gtx.Ops, image.Rect(0, 0, btnSide, btnSide), btnRad, ColorHoverTint)
					c = ColorTextPrimary
				}
				icp := dp(gtx, 13)
				o := op.Offset(image.Pt((btnSide-icp)/2, (btnSide-icp)/2)).Push(gtx.Ops)
				DrawIcon(gtx.Ops, IconPin, icp, c)
				o.Pop()
			}
			return layout.Dimensions{Size: image.Pt(btnSide, btnSide)}
		})
		pst.Pop()
	}

	// Comfortable 24x24dp close button with crisp 12dp × glyph (revealed on row hover).
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(btnSide, btnSide))
	st := op.Offset(image.Pt(closeX, btnY)).Push(gtx.Ops)
	s.tabCloses[i].Layout(cg, func(gtx layout.Context) layout.Dimensions {
		if showActions {
			c := ColorTextSecondary
			if s.tabCloses[i].Hovered() {
				FillRRect(gtx.Ops, image.Rect(0, 0, btnSide, btnSide), btnRad, ColorHoverTint)
				c = ColorTextPrimary
			}
			icp := dp(gtx, 12)
			o := op.Offset(image.Pt((btnSide-icp)/2, (btnSide-icp)/2)).Push(gtx.Ops)
			DrawIcon(gtx.Ops, IconClose, icp, c)
			o.Pop()
		}
		return layout.Dimensions{Size: image.Pt(btnSide, btnSide)}
	})
	st.Pop()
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

func (s *SidebarWidget) footer(gtx layout.Context, th *UITheme, state *BrowserState, ps types.PoisonStats, mods []types.ModInfo, cb SidebarCallbacks) layout.Dimensions {
	if s.poison.Clicked(gtx) {
		fire(cb.OnTogglePoisonDrawer)
	}
	if s.mods.Clicked(gtx) {
		fire(cb.OnToggleModsDrawer)
	}
	if s.about.Clicked(gtx) {
		fire(cb.OnOpenAbout)
	}
	active := 0
	for _, m := range mods {
		if m.Enabled {
			active++
		}
	}
	rowH := dp(gtx, 30)
	row := func(c *widget.Clickable, body func(gtx layout.Context) layout.Dimensions) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			w := gtx.Constraints.Max.X
			gtx.Constraints = layout.Exact(image.Pt(w, rowH))
			return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				r := image.Rect(0, 0, w, rowH)
				bg := ColorTileBg
				if c.Hovered() {
					bg = ColorHoverTint
				}
				FillRRect(gtx.Ops, r, dp(gtx, 8), bg)
				StrokeRRect(gtx.Ops, r, dp(gtx, 8), 1, ColorBorderSoft)
				return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
						return body(gtx)
					})
				})
			})
		}
	}
	gap := layout.Spacer{Height: unit.Dp(6)}
	return layout.Flex{Axis: layout.Vertical, Alignment: layout.Start}.Layout(gtx,
		layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
		layout.Rigid(row(&s.poison, func(gtx layout.Context) layout.Dimensions {
			return footerItem(gtx, th, IconPoison, "Poison", fmt.Sprint(ps.TotalEvents), ps.Enabled, true)
		})),
		layout.Rigid(gap.Layout),
		layout.Rigid(row(&s.mods, func(gtx layout.Context) layout.Dimensions {
			return footerItem(gtx, th, IconMods, "Mods", fmt.Sprint(active), active > 0, false)
		})),
		layout.Rigid(gap.Layout),
		layout.Rigid(row(&s.about, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return LayoutIcon(gtx, IconSpeed, 13, ColorWarning)
				}),
				layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min = image.Point{}
					return label(gtx, th, 11.5, ColorTextSecondary, FormatSpeedPill(state.LastTimings), font.Normal)
				}),
			)
		})),
	)
}

func footerItem(gtx layout.Context, th *UITheme, kind IconKind, name, count string, on, dot bool) layout.Dimensions {
	col := ColorTextMuted
	if on {
		col = ColorCyan
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := LayoutIcon(gtx, kind, 14, col)
			if dot && on {
				r := dp(gtx, 2)
				c := image.Pt(d.Size.X-r, r)
				FillRRect(gtx.Ops, image.Rect(c.X-r, c.Y-r, c.X+r, c.Y+r), r, ColorCyan)
			}
			return d
		}),
		layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Point{}
			return label(gtx, th, 12, ColorTextPrimary, name, font.Medium)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 0)}
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Point{}
			return label(gtx, th, 11.5, col, count, font.Normal)
		}),
	)
}

var _ = text.Start
