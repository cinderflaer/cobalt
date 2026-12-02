package ui

import (
	"fmt"
	"image"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/cinderflaer/cobalt/internal/types"
)

// DrawerCallbacks are the actions slide-over drawers can trigger.
type DrawerCallbacks struct {
	OnClose             func()
	OnSetPoisoning      func(enabled bool)
	OnTriggerDecoyBurst func()
	OnSetModEnabled     func(id string, enabled bool)
	OnReloadMods        func()
	OnNavigate          func(rawURL string)
	IsCoreMod           func(id string) bool
}

// DrawerWidget renders slide-over inspector drawers.
type DrawerWidget struct {
	scrim     widget.Clickable
	panel     widget.Clickable
	closeBtn  widget.Clickable
	toggle    widget.Clickable
	burst     widget.Clickable
	reload    widget.Clickable
	footer    widget.Clickable
	list      widget.List
	modToggle map[string]*widget.Clickable
}

// NewDrawerWidget creates a DrawerWidget.
func NewDrawerWidget() *DrawerWidget {
	return &DrawerWidget{
		list:      widget.List{List: layout.List{Axis: layout.Vertical}},
		modToggle: map[string]*widget.Clickable{},
	}
}

const drawerMaxEvents = 15

// Layout renders the drawer overlay for kind; returns zero Dimensions for DrawerNone.
func (d *DrawerWidget) Layout(gtx layout.Context, th *UITheme, kind DrawerKind, poisonStats types.PoisonStats, mods []types.ModInfo, cb DrawerCallbacks) layout.Dimensions {
	if kind == DrawerNone {
		return layout.Dimensions{}
	}
	size := gtx.Constraints.Max
	close := func() {
		if cb.OnClose != nil {
			cb.OnClose()
		}
	}
	if d.scrim.Clicked(gtx) || d.closeBtn.Clicked(gtx) {
		close()
	}

	// Scrim (click to dismiss).
	gtx.Constraints.Min = size
	d.scrim.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		FillRect(gtx.Ops, image.Rectangle{Max: size}, ColorScrim)
		return layout.Dimensions{Size: size}
	})

	inset := gtx.Dp(ViewportInsetDp)
	w := gtx.Dp(DrawerWidthDp)
	if w > size.X-2*inset {
		w = size.X - 2*inset
	}
	h := size.Y - 2*inset
	if w < 0 || h < 0 {
		return layout.Dimensions{Size: size}
	}
	gtx.Constraints.Min = image.Pt(w, h)
	gtx.Constraints.Max = image.Pt(w, h)
	layout.E.Layout(layout.Context{
		Constraints: layout.Exact(size),
		Metric:      gtx.Metric,
		Now:         gtx.Now,
		Locale:      gtx.Locale,
		Values:      gtx.Values,
		Source:      gtx.Source,
		Ops:         gtx.Ops,
	}, func(ogtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: unit.Dp(ViewportInsetDp), Bottom: unit.Dp(ViewportInsetDp), Right: unit.Dp(ViewportInsetDp)}.Layout(ogtx, func(_ layout.Context) layout.Dimensions {
			return d.panel.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return pgSurface(gtx, ColorSurfaceGlass, ColorDivider, CornerRadiusDp, 0, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min = gtx.Constraints.Max
					return layout.UniformInset(16).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min = gtx.Constraints.Max
						if kind == DrawerPoison {
							return d.poison(gtx, th, poisonStats, cb)
						}
						return d.mods(gtx, th, mods, cb)
					})
				})
			})
		})
	})
	return layout.Dimensions{Size: size}
}

func (d *DrawerWidget) header(gtx layout.Context, th *UITheme, title string, extras ...layout.Widget) layout.Dimensions {
	ch := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return pgLabel(gtx, th, 18, title, ColorTextPrimary)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 0)}
		}),
	}
	for _, e := range extras {
		ch = append(ch, layout.Rigid(e), layout.Rigid(layout.Spacer{Width: 8}.Layout))
	}
	ch = append(ch, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return pgButton(gtx, th, &d.closeBtn, "×", false)
	}))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, ch...)
}

func (d *DrawerWidget) footerLink(gtx layout.Context, th *UITheme, txt, url string, cb DrawerCallbacks) layout.Dimensions {
	if d.footer.Clicked(gtx) {
		if cb.OnNavigate != nil {
			cb.OnNavigate(url)
		}
		if cb.OnClose != nil {
			cb.OnClose()
		}
	}
	return d.footer.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		col := ColorAccentBright
		if d.footer.Hovered() {
			col = ColorTextPrimary
		}
		return layout.Inset{Top: 8, Bottom: 2}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return pgLabel(gtx, th, 13, txt, col)
		})
	})
}

func (d *DrawerWidget) poison(gtx layout.Context, th *UITheme, st types.PoisonStats, cb DrawerCallbacks) layout.Dimensions {
	if d.toggle.Clicked(gtx) && cb.OnSetPoisoning != nil {
		cb.OnSetPoisoning(!st.Enabled)
	}
	if d.burst.Clicked(gtx) && cb.OnTriggerDecoyBurst != nil {
		cb.OnTriggerDecoyBurst()
	}
	events := st.RecentEvents
	if len(events) > drawerMaxEvents {
		events = events[:drawerMaxEvents]
	}
	cell := func(n string, v uint64) layout.FlexChild {
		return layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return pgMetric(gtx, th, n, v) })
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return d.header(gtx, th, "Data Poisoning") }),
		layout.Rigid(layout.Spacer{Height: 14}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return pgSwitch(gtx, th, &d.toggle, st.Enabled, "Active", "Paused")
				}),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return pgButton(gtx, th, &d.burst, "Send Decoy Burst", true)
				}))
		}),
		layout.Rigid(layout.Spacer{Height: 14}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{}.Layout(gtx, cell("Decoys", st.DecoysSent), layout.Rigid(layout.Spacer{Width: 8}.Layout), cell("Params", st.TrackerParamsPoisoned))
				}),
				layout.Rigid(layout.Spacer{Height: 8}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{}.Layout(gtx, cell("Cookies", st.CookiesPoisoned), layout.Rigid(layout.Spacer{Width: 8}.Layout), cell("Blocked", st.TrackersShortCircuited))
				}))
		}),
		layout.Rigid(layout.Spacer{Height: 14}.Layout),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if len(events) == 0 {
				return pgLabel(gtx, th, 12, "No events yet.", ColorTextMuted)
			}
			return d.scroll(gtx, th, len(events), func(gtx layout.Context, i int) layout.Dimensions {
				return pgEventRow(gtx, th, events[i], true)
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return d.footerLink(gtx, th, "Open Full Dashboard →", "cobalt://poison", cb)
		}),
	)
}

func (d *DrawerWidget) scroll(gtx layout.Context, th *UITheme, n int, el layout.ListElement) layout.Dimensions {
	return d.list.List.Layout(gtx, n, el)
}

func (d *DrawerWidget) mods(gtx layout.Context, th *UITheme, mods []types.ModInfo, cb DrawerCallbacks) layout.Dimensions {
	if d.reload.Clicked(gtx) && cb.OnReloadMods != nil {
		cb.OnReloadMods()
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return d.header(gtx, th, "Mods",
				func(gtx layout.Context) layout.Dimensions {
					return pgPill(gtx, th, fmt.Sprintf("%d active", pgCountEnabled(mods)), ColorAccentBright, ColorAccentSoft)
				},
				func(gtx layout.Context) layout.Dimensions {
					return pgButton(gtx, th, &d.reload, "Reload", false)
				})
		}),
		layout.Rigid(layout.Spacer{Height: 14}.Layout),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if len(mods) == 0 {
				return pgLabel(gtx, th, 12, "No mods found.", ColorTextMuted)
			}
			return d.scroll(gtx, th, len(mods), func(gtx layout.Context, i int) layout.Dimensions {
				mod := mods[i]
				isCore := IsCoreMod(mod, cb.IsCoreMod)
				clk := pgClick(d.modToggle, mod.ID)
				if !isCore && clk.Clicked(gtx) && cb.OnSetModEnabled != nil {
					cb.OnSetModEnabled(mod.ID, !mod.Enabled)
				}
				return layout.Inset{Bottom: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return pgSurface(gtx, ColorSurface, ColorBorderSoft, CornerRadiusDp, 12, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
								return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
											layout.Rigid(func(gtx layout.Context) layout.Dimensions {
												return pgLabel(gtx, th, 14, mod.Name, ColorTextPrimary)
											}),
											layout.Rigid(layout.Spacer{Width: 6}.Layout),
											layout.Rigid(func(gtx layout.Context) layout.Dimensions {
												if mod.HasJS {
													return pgPill(gtx, th, "JS", ColorWarning, ColorWarningSoft)
												}
												return layout.Dimensions{}
											}),
											layout.Rigid(layout.Spacer{Width: 4}.Layout),
											layout.Rigid(func(gtx layout.Context) layout.Dimensions {
												if mod.HasCSS {
													return pgPill(gtx, th, "CSS", ColorCyan, ColorCyanSoft)
												}
												return layout.Dimensions{}
											}))
									}),
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										if mod.Description == "" {
											return layout.Dimensions{}
										}
										return pgLabel(gtx, th, 12, mod.Description, ColorTextSecondary)
									}))
							}),
							layout.Rigid(layout.Spacer{Width: 8}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if isCore {
									return pgCoreBadge(gtx, th)
								}
								return pgSwitch(gtx, th, clk, mod.Enabled, "On", "Off")
							}))
					})
				})
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return d.footerLink(gtx, th, "Open Mod Manager →", "cobalt://mods", cb)
		}),
	)
}
