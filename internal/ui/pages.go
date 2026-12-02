package ui

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/cinderflaer/cobalt/internal/types"
)

// PagesCallbacks are the actions built-in pages can trigger.
type PagesCallbacks struct {
	OnSetPoisoning      func(enabled bool)
	OnTriggerDecoyBurst func()
	OnSetModEnabled     func(id string, enabled bool)
	OnReloadMods        func()
	OnNavigate          func(rawURL string)
	IsCoreMod           func(id string) bool
}

// PagesWidget renders the built-in cobalt:// pages.
type PagesWidget struct {
	list       widget.List
	homeSearch widget.Editor
	toggle     widget.Clickable
	burst      widget.Clickable
	reload     widget.Clickable
	modToggle  map[string]*widget.Clickable
}

// NewPagesWidget creates a PagesWidget.
func NewPagesWidget() *PagesWidget {
	p := &PagesWidget{
		list:      widget.List{List: layout.List{Axis: layout.Vertical}},
		modToggle: map[string]*widget.Clickable{},
	}
	p.homeSearch.SingleLine = true
	p.homeSearch.Submit = true
	return p
}

// ---- shared drawing helpers (also used by drawers.go) ----

func pgLabel(gtx layout.Context, th *UITheme, size float32, txt string, col color.NRGBA) layout.Dimensions {
	l := material.Label(th.Material, unit.Sp(size), txt)
	l.Color = col
	return l.Layout(gtx)
}

// pgSurface draws content inside a rounded filled (and optionally bordered) box.
func pgSurface(gtx layout.Context, bg, border color.NRGBA, radiusDp, padDp int, w layout.Widget) layout.Dimensions {
	m := op.Record(gtx.Ops)
	dims := layout.UniformInset(unit.Dp(padDp)).Layout(gtx, w)
	c := m.Stop()
	r := gtx.Dp(unit.Dp(radiusDp))
	rect := image.Rectangle{Max: dims.Size}
	FillRRect(gtx.Ops, rect, r, bg)
	StrokeRRect(gtx.Ops, rect, r, 1, border)
	c.Add(gtx.Ops)
	return dims
}

func pgPill(gtx layout.Context, th *UITheme, txt string, fg, bg color.NRGBA) layout.Dimensions {
	m := op.Record(gtx.Ops)
	gtx.Constraints.Min = image.Point{}
	dims := layout.Inset{Top: 2, Bottom: 2, Left: 8, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return pgLabel(gtx, th, 11, txt, fg)
	})
	c := m.Stop()
	FillRRect(gtx.Ops, image.Rectangle{Max: dims.Size}, dims.Size.Y/2, bg)
	c.Add(gtx.Ops)
	return dims
}

// pgButton renders a clickable pill button.
func pgButton(gtx layout.Context, th *UITheme, c *widget.Clickable, txt string, primary bool) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		bg, fg, bd := ColorTileBg, ColorTextPrimary, ColorDivider
		if primary {
			bg, fg, bd = ColorAccent, ColorTextPrimary, ColorAccentBright
		}
		if c.Hovered() {
			if primary {
				bg = ColorAccentBright
			} else {
				bg = ColorHoverTint
			}
		}
		m := op.Record(gtx.Ops)
		gtx.Constraints.Min = image.Point{}
		dims := layout.Inset{Top: 7, Bottom: 7, Left: 14, Right: 14}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return pgLabel(gtx, th, 13, txt, fg)
		})
		cl := m.Stop()
		r := gtx.Dp(unit.Dp(PillRadiusDp))
		rect := image.Rectangle{Max: dims.Size}
		FillRRect(gtx.Ops, rect, r, bg)
		StrokeRRect(gtx.Ops, rect, r, 1, bd)
		cl.Add(gtx.Ops)
		return dims
	})
}

// pgCoreBadge renders a crisp muted non-toggleable CORE badge for locked engine modules.
func pgCoreBadge(gtx layout.Context, th *UITheme) layout.Dimensions {
	m := op.Record(gtx.Ops)
	gtx.Constraints.Min = image.Point{}
	dims := layout.Inset{Top: 5, Bottom: 5, Left: 10, Right: 11}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				sz := gtx.Dp(6)
				FillRRect(gtx.Ops, image.Rect(0, 0, sz, sz), sz/2, ColorAccentBright)
				return layout.Dimensions{Size: image.Pt(sz, sz)}
			}),
			layout.Rigid(layout.Spacer{Width: 6}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return pgLabel(gtx, th, 11, "CORE", ColorTextSecondary)
			}),
		)
	})
	cl := m.Stop()
	rect := image.Rectangle{Max: dims.Size}
	FillRRect(gtx.Ops, rect, dims.Size.Y/2, ColorActivePill)
	StrokeRRect(gtx.Ops, rect, dims.Size.Y/2, 1, ColorDivider)
	cl.Add(gtx.Ops)
	return dims
}

// pgSwitch renders a toggle pill showing on/off state.
func pgSwitch(gtx layout.Context, th *UITheme, c *widget.Clickable, on bool, onTxt, offTxt string) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		txt, fg, bg := offTxt, ColorTextSecondary, ColorActivePill
		if on {
			txt, fg, bg = onTxt, ColorSuccess, ColorSuccessSoft
		}
		m := op.Record(gtx.Ops)
		gtx.Constraints.Min = image.Point{}
		dims := layout.Inset{Top: 6, Bottom: 6, Left: 10, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					sz := gtx.Dp(8)
					FillRRect(gtx.Ops, image.Rect(0, 0, sz, sz), sz/2, fg)
					return layout.Dimensions{Size: image.Pt(sz, sz)}
				}),
				layout.Rigid(layout.Spacer{Width: 7}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return pgLabel(gtx, th, 12, txt, fg)
				}),
			)
		})
		cl := m.Stop()
		rect := image.Rectangle{Max: dims.Size}
		FillRRect(gtx.Ops, rect, dims.Size.Y/2, bg)
		StrokeRRect(gtx.Ops, rect, dims.Size.Y/2, 1, WithAlpha(fg, 0x55))
		cl.Add(gtx.Ops)
		return dims
	})
}

func pgKindColors(k types.PoisonKind) (fg, bg color.NRGBA) {
	switch k {
	case types.PoisonDecoyTraffic:
		return ColorCyan, ColorCyanSoft
	case types.PoisonTrackerParam:
		return ColorAccentBright, ColorAccentSoft
	case types.PoisonCookie:
		return ColorWarning, ColorWarningSoft
	case types.PoisonBeaconSpoof:
		return ColorDanger, ColorDangerSoft
	case types.PoisonShortCircuit:
		return ColorSuccess, ColorSuccessSoft
	default:
		return ColorTextSecondary, ColorActivePill
	}
}

func pgKindName(k types.PoisonKind) string {
	return strings.ReplaceAll(string(k), "_", " ")
}

func pgEventRow(gtx layout.Context, th *UITheme, ev types.PoisonEvent, compact bool) layout.Dimensions {
	fg, bg := pgKindColors(ev.Kind)
	detail := ev.Detail
	if ev.StatusCode > 0 {
		detail = strings.TrimSpace(fmt.Sprintf("%s · %d", detail, ev.StatusCode))
	}
	return layout.Inset{Top: 5, Bottom: 5}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return pgLabel(gtx, th, 11, ev.Timestamp.Format("15:04:05"), ColorTextMuted)
					}),
					layout.Rigid(layout.Spacer{Width: 8}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return pgPill(gtx, th, pgKindName(ev.Kind), fg, bg)
					}),
					layout.Rigid(layout.Spacer{Width: 8}.Layout),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = 0
						return pgLabel(gtx, th, 12, ev.Target, ColorTextPrimary)
					}),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if detail == "" || compact {
					return layout.Dimensions{}
				}
				return layout.Inset{Top: 2}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return pgLabel(gtx, th, 12, detail, ColorTextSecondary)
				})
			}),
		)
	})
}

func pgMetric(gtx layout.Context, th *UITheme, name string, v uint64) layout.Dimensions {
	return pgSurface(gtx, ColorSurface, ColorBorderSoft, CornerRadiusDp, 12, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return pgLabel(gtx, th, 22, fmt.Sprintf("%d", v), ColorTextPrimary)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return pgLabel(gtx, th, 11, name, ColorTextSecondary)
			}),
		)
	})
}

func pgEmpty(gtx layout.Context, th *UITheme, title, sub string) layout.Dimensions {
	return pgSurface(gtx, ColorSurface, ColorBorderSoft, CornerRadiusDp, 28, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return pgLabel(gtx, th, 15, title, ColorTextPrimary)
				}),
				layout.Rigid(layout.Spacer{Height: 6}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return pgLabel(gtx, th, 12, sub, ColorTextSecondary)
				}),
			)
		})
	})
}

func pgClick(m map[string]*widget.Clickable, id string) *widget.Clickable {
	c, ok := m[id]
	if !ok {
		c = new(widget.Clickable)
		m[id] = c
	}
	return c
}

func pgCountEnabled(mods []types.ModInfo) int {
	n := 0
	for _, m := range mods {
		if m.Enabled {
			n++
		}
	}
	return n
}

// Layout renders the page for route.
func (p *PagesWidget) Layout(gtx layout.Context, th *UITheme, route InternalRoute, identity types.FirefoxIdentity, poisonStats types.PoisonStats, mods []types.ModInfo, modDirs []string, timings types.PageTimings, cb PagesCallbacks) layout.Dimensions {
	size := gtx.Constraints.Max
	rect := image.Rectangle{Max: size}

	if route == RouteHome {
		PaintFrostedAtmosphere(gtx.Ops, rect, false)
		gtx.Constraints.Min = size
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Point{}
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return pgLabel(gtx, th, 52, "Cobalt", ColorWordmark)
				}),
				layout.Rigid(layout.Spacer{Height: unit.Dp(24)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return p.layoutHomeSearch(gtx, th, size.X, cb)
				}),
			)
		})
	}

	PaintFrostedAtmosphere(gtx.Ops, rect, true)

	var items []layout.Widget
	switch route {
	case RoutePoison:
		items = p.poisonItems(th, poisonStats, cb)
	case RouteMods:
		items = p.modsItems(th, mods, modDirs, cb)
	case RouteAbout:
		items = p.aboutItems(th, identity, timings)
	}

	gtx.Constraints.Min = size
	maxW := gtx.Dp(840)
	pad := gtx.Dp(24)
	return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		w := size.X - 2*pad
		if w > maxW {
			w = maxW
		}
		if w < 0 {
			w = 0
		}
		gtx.Constraints.Min = image.Pt(w, size.Y)
		gtx.Constraints.Max = image.Pt(w, size.Y)
		return material.List(th.Material, &p.list).Layout(gtx, len(items)+2, func(gtx layout.Context, i int) layout.Dimensions {
			if i == 0 || i == len(items)+1 {
				return layout.Spacer{Height: 28}.Layout(gtx)
			}
			return items[i-1](gtx)
		})
	})
}

func (p *PagesWidget) layoutHomeSearch(gtx layout.Context, th *UITheme, viewportW int, cb PagesCallbacks) layout.Dimensions {
	for {
		ev, ok := p.homeSearch.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			query := strings.TrimSpace(p.homeSearch.Text())
			p.homeSearch.SetText("")
			p.homeSearch.SetCaret(0, 0)
			gtx.Execute(key.FocusCmd{Tag: nil})
			if query != "" && cb.OnNavigate != nil {
				cb.OnNavigate(query)
			}
		}
	}

	padX := gtx.Dp(unit.Dp(32))
	w := gtx.Dp(unit.Dp(460))
	if avail := viewportW - 2*padX; avail < w {
		w = avail
	}
	if w <= 0 {
		return layout.Dimensions{}
	}
	h := gtx.Dp(unit.Dp(44))
	rad := gtx.Dp(unit.Dp(12))
	r := image.Rect(0, 0, w, h)

	focused := gtx.Focused(&p.homeSearch)
	FillRRect(gtx.Ops, r, rad, WithAlpha(ColorOmniboxBg, 0xD8))
	borderCol := ColorOmniboxBorder
	strokeW := float32(1)
	iconCol := ColorTextMuted
	if focused {
		borderCol = ColorAccent
		strokeW = 1.25
		iconCol = ColorTextSecondary
	}
	StrokeRRect(gtx.Ops, r, rad, strokeW, borderCol)

	gtx.Constraints = layout.Exact(image.Pt(w, h))
	return layout.Inset{Left: unit.Dp(14), Right: unit.Dp(14)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return LayoutIcon(gtx, IconSearch, 16, iconCol)
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
					e := material.Editor(th.Material, &p.homeSearch, "Search or enter URL...")
					e.TextSize = unit.Sp(14)
					e.Color = ColorTextPrimary
					e.HintColor = ColorTextMuted
					e.SelectionColor = ColorAccentSoft
					return e.Layout(gtx)
				})
			}),
		)
	})
}

func pgGap(h int) layout.Widget { return layout.Spacer{Height: unit.Dp(h)}.Layout }

func pgTitleRow(gtx layout.Context, th *UITheme, title string, extras ...layout.Widget) layout.Dimensions {
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return pgLabel(gtx, th, 24, title, ColorTextPrimary)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 0)}
		}),
	}
	for _, e := range extras {
		e := e
		children = append(children, layout.Rigid(layout.Spacer{Width: 10}.Layout), layout.Rigid(e))
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

func (p *PagesWidget) poisonItems(th *UITheme, st types.PoisonStats, cb PagesCallbacks) []layout.Widget {
	items := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			if p.toggle.Clicked(gtx) && cb.OnSetPoisoning != nil {
				cb.OnSetPoisoning(!st.Enabled)
			}
			if p.burst.Clicked(gtx) && cb.OnTriggerDecoyBurst != nil {
				cb.OnTriggerDecoyBurst()
			}
			return pgTitleRow(gtx, th, "Data Poisoning",
				func(gtx layout.Context) layout.Dimensions {
					return pgSwitch(gtx, th, &p.toggle, st.Enabled, "Active", "Paused")
				},
				func(gtx layout.Context) layout.Dimensions {
					return pgButton(gtx, th, &p.burst, "Send Decoy Burst", true)
				})
		},
		pgGap(20),
		func(gtx layout.Context) layout.Dimensions {
			vals := []struct {
				n string
				v uint64
			}{
				{"Decoys Sent", st.DecoysSent}, {"Params Poisoned", st.TrackerParamsPoisoned},
				{"Cookies Poisoned", st.CookiesPoisoned}, {"Beacons Spoofed", st.BeaconsSpoofed},
				{"Trackers Blocked", st.TrackersShortCircuited},
			}
			var ch []layout.FlexChild
			for i, v := range vals {
				v := v
				if i > 0 {
					ch = append(ch, layout.Rigid(layout.Spacer{Width: 10}.Layout))
				}
				ch = append(ch, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return pgMetric(gtx, th, v.n, v.v)
				}))
			}
			return layout.Flex{}.Layout(gtx, ch...)
		},
		pgGap(24),
		func(gtx layout.Context) layout.Dimensions {
			return pgLabel(gtx, th, 15, "Live Events", ColorTextSecondary)
		},
		pgGap(10),
	}
	if len(st.RecentEvents) == 0 {
		return append(items, func(gtx layout.Context) layout.Dimensions {
			return pgEmpty(gtx, th, "All quiet", "Poisoning events will appear here as they happen.")
		})
	}
	for _, ev := range st.RecentEvents {
		ev := ev
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return pgSurface(gtx, ColorSurface, ColorBorderSoft, CornerRadiusDp, 10, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return pgEventRow(gtx, th, ev, false)
			})
		}, pgGap(6))
	}
	return items
}

func (p *PagesWidget) modsItems(th *UITheme, mods []types.ModInfo, modDirs []string, cb PagesCallbacks) []layout.Widget {
	items := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			if p.reload.Clicked(gtx) && cb.OnReloadMods != nil {
				cb.OnReloadMods()
			}
			return pgTitleRow(gtx, th, "Mods",
				func(gtx layout.Context) layout.Dimensions {
					return pgPill(gtx, th, fmt.Sprintf("%d / %d active", pgCountEnabled(mods), len(mods)), ColorAccentBright, ColorAccentSoft)
				},
				func(gtx layout.Context) layout.Dimensions {
					return pgButton(gtx, th, &p.reload, "Reload Mods", false)
				})
		},
		pgGap(20),
	}
	if len(mods) == 0 {
		dirs := "No mod directories configured."
		if len(modDirs) > 0 {
			dirs = "Looking in: " + strings.Join(modDirs, ", ")
		}
		return append(items, func(gtx layout.Context) layout.Dimensions {
			return pgEmpty(gtx, th, "No mods installed", dirs)
		})
	}
	for _, mod := range mods {
		mod := mod
		isCore := IsCoreMod(mod, cb.IsCoreMod)
		clk := pgClick(p.modToggle, mod.ID)
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			if !isCore && clk.Clicked(gtx) && cb.OnSetModEnabled != nil {
				cb.OnSetModEnabled(mod.ID, !mod.Enabled)
			}
			return pgSurface(gtx, ColorSurface, ColorBorderSoft, CornerRadiusDp, 16, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				meta := strings.TrimSpace(mod.Version)
				if mod.Author != "" {
					if meta != "" {
						meta += " · "
					}
					meta += "by " + mod.Author
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
								return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										return pgLabel(gtx, th, 16, mod.Name, ColorTextPrimary)
									}),
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										if meta == "" {
											return layout.Dimensions{}
										}
										return pgLabel(gtx, th, 12, meta, ColorTextMuted)
									}))
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if isCore {
									return pgCoreBadge(gtx, th)
								}
								return pgSwitch(gtx, th, clk, mod.Enabled, "Enabled", "Disabled")
							}))
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if mod.Description == "" {
							return layout.Dimensions{}
						}
						return layout.Inset{Top: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return pgLabel(gtx, th, 13, mod.Description, ColorTextSecondary)
						})
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return pgBadges(gtx, th, mod)
						})
					}),
				)
			})
		}, pgGap(10))
	}
	return items
}

// pgBadges lays out mod badges in a wrapping-free row (JS/CSS, hooks, matches, error).
func pgBadges(gtx layout.Context, th *UITheme, mod types.ModInfo) layout.Dimensions {
	var ch []layout.FlexChild
	add := func(txt string, fg, bg color.NRGBA) {
		ch = append(ch, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Right: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return pgPill(gtx, th, txt, fg, bg)
			})
		}))
	}
	if mod.HasJS {
		add("JS", ColorWarning, ColorWarningSoft)
	}
	if mod.HasCSS {
		add("CSS", ColorCyan, ColorCyanSoft)
	}
	for _, h := range mod.Hooks {
		if strings.EqualFold(strings.TrimSpace(h), "core") {
			continue
		}
		add(h, ColorAccentBright, ColorAccentSoft)
	}
	for i, m := range mod.Matches {
		if i >= 2 {
			add(fmt.Sprintf("+%d", len(mod.Matches)-2), ColorTextSecondary, ColorActivePill)
			break
		}
		add(m, ColorTextSecondary, ColorActivePill)
	}
	if mod.LastError != "" {
		add("⚠ "+mod.LastError, ColorDanger, ColorDangerSoft)
	}
	if len(ch) == 0 {
		return layout.Dimensions{}
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, ch...)
}

func (p *PagesWidget) aboutItems(th *UITheme, id types.FirefoxIdentity, t types.PageTimings) []layout.Widget {
	kv := func(k, v string) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			if v == "" {
				v = "—"
			}
			return layout.Inset{Top: 5, Bottom: 5}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Dp(150)
						return pgLabel(gtx, th, 12, k, ColorTextSecondary)
					}),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return pgLabel(gtx, th, 12, v, ColorTextPrimary)
					}))
			})
		}
	}
	card := func(rows ...layout.Widget) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			return pgSurface(gtx, ColorSurface, ColorBorderSoft, CornerRadiusDp, 16, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				ch := make([]layout.FlexChild, len(rows))
				for i, r := range rows {
					ch[i] = layout.Rigid(r)
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, ch...)
			})
		}
	}
	heading := func(s string) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Bottom: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return pgLabel(gtx, th, 15, s, ColorTextPrimary)
			})
		}
	}
	bar := func(name string, ms float64) layout.Widget {
		total := t.TotalMs
		return func(gtx layout.Context) layout.Dimensions {
			frac := 0.0
			if total > 0 {
				frac = ms / total
			}
			if frac > 1 {
				frac = 1
			}
			return layout.Inset{Top: 5, Bottom: 5}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Dp(150)
						return pgLabel(gtx, th, 12, name, ColorTextSecondary)
					}),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						h := gtx.Dp(6)
						w := gtx.Constraints.Max.X
						FillRRect(gtx.Ops, image.Rect(0, 0, w, h), h/2, ColorSurfaceDeep)
						FillRRect(gtx.Ops, image.Rect(0, 0, int(float64(w)*frac), h), h/2, ColorAccent)
						return layout.Dimensions{Size: image.Pt(w, h)}
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Dp(80)
						return layout.E.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return pgLabel(gtx, th, 12, fmt.Sprintf("%.2f ms", ms), ColorTextPrimary)
						})
					}))
			})
		}
	}
	us := func(v int64) float64 { return float64(v) / 1000 }
	return []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return pgTitleRow(gtx, th, "About Cobalt") },
		pgGap(20),
		card(heading("Firefox 133 Identity"),
			kv("User-Agent", id.UserAgent), kv("TLS Profile", id.TLSProfile),
			kv("Platform", id.Platform), kv("App Version", id.AppVersion),
			kv("Accept-Language", id.AcceptLanguage), kv("Accept-Encoding", id.AcceptEncoding),
			kv("Do Not Track", id.DoNotTrack), kv("Sec-GPC", id.SecGPC)),
		pgGap(20),
		card(heading("Last Page Timings"),
			kv("Total", fmt.Sprintf("%.2f ms", t.TotalMs)),
			bar("DNS", t.DNSMs), bar("TLS", t.TLSMs), bar("TTFB", t.TTFBMs),
			bar("Parse", us(t.ParseUs)),
			kv("JS", fmt.Sprintf("%d µs (%d scripts)", t.ScriptUs, t.ScriptsExecuted)),
			bar("Style", us(t.StyleUs)),
			bar("Layout", us(t.LayoutUs)), bar("Paint", us(t.PaintUs)),
			kv("Subresources", fmt.Sprintf("%d", t.SubresourcesFetched)),
			kv("Cache Hits", fmt.Sprintf("%d", t.CacheHits)),
			kv("Trackers Short-Circuited", fmt.Sprintf("%d", t.TrackersShortCircuited))),
	}
}
