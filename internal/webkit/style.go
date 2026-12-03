package webkit

// cobaltGTKCSS defines Cobalt's Wayland ARGB translucent frosted-glass GTK4 stylesheet.
const cobaltGTKCSS = `
window.cobalt-window,
window.cobalt-window.background {
  background-color: rgba(16, 22, 32, 0.72);
  background-image: none;
  border-radius: 12px;
  color: #ECF2F8;
  box-shadow: none;
}

.cobalt-root {
  background-color: transparent;
}

.cobalt-sidebar {
  background-color: transparent;
  padding: 8px 8px 8px 10px;
}

.cobalt-collapsed-rail {
  background-color: transparent;
  padding: 10px 0 10px 8px;
}

.cobalt-viewport-frame {
  margin: 8px 8px 8px 0;
  border-radius: 10px;
  border: 1px solid rgba(120, 148, 180, 0.22);
  overflow: hidden;
  background-color: transparent;
}

.cobalt-viewport-frame.sidebar-hidden {
  margin-left: 8px;
}

.cobalt-progress-bar {
  min-height: 2px;
  background-color: transparent;
}
.cobalt-progress-bar trough {
  min-height: 2px;
  background-color: transparent;
  border: none;
}
.cobalt-progress-bar progress {
  min-height: 2px;
  background-color: #4A89F3;
  border-radius: 1px;
}

/* Top navigation bar buttons */
.cobalt-nav-row {
  margin-bottom: 8px;
}

button.cobalt-icon-btn {
  min-width: 28px;
  min-height: 28px;
  padding: 4px;
  border-radius: 7px;
  border: 1px solid transparent;
  background-color: transparent;
  background-image: none;
  box-shadow: none;
  color: #C4D3E3;
  transition: background-color 110ms ease, border-color 110ms ease;
}
button.cobalt-icon-btn:hover {
  background-color: rgba(96, 122, 152, 0.42);
  border-color: rgba(148, 178, 212, 0.22);
  color: #F0F6FC;
}
button.cobalt-icon-btn:active {
  background-color: rgba(110, 138, 170, 0.56);
}
button.cobalt-icon-btn:disabled {
  opacity: 0.36;
  background-color: transparent;
}

/* Slim rounded domain-only omnibox */
entry.cobalt-omnibox {
  min-height: 30px;
  padding: 2px 10px;
  margin-bottom: 10px;
  border-radius: 9px;
  border: 1px solid rgba(112, 138, 168, 0.36);
  background-color: rgba(54, 68, 86, 0.68);
  background-image: none;
  color: #ECF2F8;
  caret-color: #6EACFA;
  font-size: 12.5px;
  box-shadow: none;
  transition: border-color 120ms ease, background-color 120ms ease;
}
entry.cobalt-omnibox:hover {
  background-color: rgba(64, 82, 104, 0.76);
  border-color: rgba(132, 160, 194, 0.48);
}
entry.cobalt-omnibox:focus-within {
  background-color: rgba(46, 60, 78, 0.88);
  border-color: #4A89F3;
  box-shadow: 0 0 0 1px rgba(74, 137, 243, 0.35);
}
entry.cobalt-omnibox placeholder {
  color: #7E92A8;
}

/* Move-Not-Copy Pinned Tabs 3-column grid */
.cobalt-pin-grid {
  margin-bottom: 8px;
}
.cobalt-pin-grid flowboxchild {
  padding: 0;
  margin: 0;
  background-color: transparent;
}

.cobalt-pin-tile {
  border-radius: 9px;
  border: 1px solid rgba(120, 148, 180, 0.22);
  background-color: rgba(54, 68, 86, 0.56);
  min-height: 38px;
  transition: background-color 110ms ease, border-color 110ms ease;
}
.cobalt-pin-tile:hover {
  background-color: rgba(74, 94, 118, 0.72);
  border-color: rgba(154, 184, 218, 0.40);
}
.cobalt-pin-tile.active {
  background-color: rgba(74, 137, 243, 0.24);
  border: 1.5px solid #4A89F3;
}

button.cobalt-pin-main {
  min-width: 54px;
  min-height: 36px;
  padding: 6px;
  border: none;
  border-radius: 8px;
  background-color: transparent;
  background-image: none;
  box-shadow: none;
}
button.cobalt-pin-main:hover {
  background-color: transparent;
}

button.cobalt-pin-unpin {
  min-width: 18px;
  min-height: 18px;
  padding: 1px;
  margin: 2px;
  border-radius: 6px;
  border: 1px solid rgba(150, 178, 210, 0.32);
  background-color: rgba(24, 34, 48, 0.88);
  background-image: none;
  box-shadow: none;
  opacity: 0;
  transition: opacity 100ms ease, background-color 100ms ease;
}
.cobalt-pin-tile:hover button.cobalt-pin-unpin,
.cobalt-pin-tile.active button.cobalt-pin-unpin {
  opacity: 0.92;
}
button.cobalt-pin-unpin:hover {
  opacity: 1;
  background-color: rgba(96, 122, 152, 0.85);
}

.cobalt-divider {
  min-height: 1px;
  margin: 4px 2px 8px;
  background-color: rgba(120, 148, 180, 0.22);
}

/* Vertical Tab List */
.cobalt-tabs-scroll {
  background-color: transparent;
}
.cobalt-tabs-scroll scrollbar slider {
  min-width: 4px;
  border-radius: 4px;
  background-color: rgba(140, 168, 200, 0.26);
}

.cobalt-tab-row {
  min-height: 34px;
  padding: 2px 4px;
  margin-bottom: 3px;
  border-radius: 8px;
  border: 1px solid transparent;
  background-color: transparent;
  transition: background-color 110ms ease, border-color 110ms ease;
}
.cobalt-tab-row:hover {
  background-color: rgba(72, 92, 118, 0.36);
}
.cobalt-tab-row.active {
  background-color: rgba(72, 92, 118, 0.55);
  border-color: rgba(132, 162, 196, 0.24);
}

button.cobalt-tab-select {
  padding: 4px 6px;
  border: none;
  border-radius: 7px;
  background-color: transparent;
  background-image: none;
  box-shadow: none;
  color: #C8D6E6;
}
button.cobalt-tab-select:hover {
  background-color: transparent;
}
.cobalt-tab-row.active button.cobalt-tab-select {
  color: #F0F6FC;
}

.cobalt-tab-title {
  font-size: 12.5px;
  color: inherit;
}

.cobalt-tab-actions {
  opacity: 0;
  transition: opacity 110ms ease;
}
.cobalt-tab-row:hover .cobalt-tab-actions,
.cobalt-tab-row.active .cobalt-tab-actions {
  opacity: 1;
}

button.cobalt-tab-pill {
  min-width: 26px;
  min-height: 24px;
  padding: 3px 5px;
  border-radius: 7px;
  border: 1px solid rgba(138, 166, 198, 0.20);
  background-color: rgba(54, 70, 90, 0.58);
  background-image: none;
  box-shadow: none;
  transition: background-color 100ms ease, border-color 100ms ease;
}
button.cobalt-tab-pill:hover {
  background-color: rgba(94, 120, 152, 0.78);
  border-color: rgba(168, 196, 226, 0.38);
}

/* + New Tab button */
button.cobalt-new-tab {
  min-height: 32px;
  margin-top: 4px;
  padding: 4px 10px;
  border-radius: 8px;
  border: 1px solid transparent;
  background-color: transparent;
  background-image: none;
  box-shadow: none;
  color: #B4C3D6;
  font-size: 12.5px;
  transition: background-color 110ms ease, color 110ms ease;
}
button.cobalt-new-tab:hover {
  background-color: rgba(84, 108, 136, 0.42);
  border-color: rgba(140, 170, 204, 0.20);
  color: #F0F6FC;
}

/* Always-accessible bottom icon dock */
.cobalt-bottom-dock {
  min-height: 36px;
  margin-top: 8px;
  padding-top: 6px;
  border-top: 1px solid rgba(120, 148, 180, 0.20);
  background-color: transparent;
}

button.cobalt-dock-btn {
  min-height: 30px;
  min-width: 30px;
  padding: 4px 7px;
  border-radius: 8px;
  border: 1px solid transparent;
  background-color: transparent;
  background-image: none;
  box-shadow: none;
  color: #B8C8DA;
  font-size: 11.5px;
  transition: background-color 110ms ease, border-color 110ms ease, color 110ms ease;
}
button.cobalt-dock-btn:hover {
  background-color: rgba(96, 122, 152, 0.46);
  border-color: rgba(154, 184, 218, 0.26);
  color: #F0F6FC;
}
button.cobalt-dock-btn.active {
  background-color: rgba(74, 137, 243, 0.28);
  border-color: rgba(110, 172, 250, 0.44);
  color: #ECF2F8;
}

.cobalt-cyan-dot {
  min-width: 6px;
  min-height: 6px;
  border-radius: 99px;
  background-color: #38BDF8;
}
.cobalt-cyan-dot.paused {
  background-color: #6B7F96;
}

/* LEFT-SIDE Frosted-Glass Slide-Over Drawer */
.cobalt-drawer {
  min-width: 320px;
  background-color: rgba(18, 26, 38, 0.86);
  border-right: 1px solid rgba(120, 148, 180, 0.28);
  padding: 16px 14px 14px;
  color: #ECF2F8;
}

.cobalt-drawer-title {
  font-size: 16px;
  font-weight: 600;
  color: #ECF2F8;
}

.cobalt-drawer-card {
  background-color: rgba(36, 48, 64, 0.68);
  border: 1px solid rgba(120, 148, 180, 0.24);
  border-radius: 10px;
  padding: 10px 12px;
  margin-bottom: 8px;
}

.cobalt-drawer-name {
  font-size: 13px;
  font-weight: 600;
  color: #ECF2F8;
}

.cobalt-drawer-desc {
  font-size: 11.5px;
  color: #A6B8CC;
}

.cobalt-core-pill {
  padding: 3px 9px;
  border-radius: 999px;
  background-color: rgba(61, 76, 95, 0.85);
  border: 1px solid rgba(124, 152, 184, 0.34);
  color: #B4C3D6;
  font-size: 10.5px;
  font-weight: 600;
}

.cobalt-metric-box {
  background-color: rgba(36, 48, 64, 0.68);
  border: 1px solid rgba(120, 148, 180, 0.22);
  border-radius: 9px;
  padding: 8px 10px;
}
.cobalt-metric-val {
  font-size: 18px;
  font-weight: 600;
  color: #DEE8F4;
}
.cobalt-metric-lbl {
  font-size: 11px;
  color: #9EB1C6;
}

button.cobalt-drawer-btn {
  padding: 5px 11px;
  border-radius: 8px;
  border: 1px solid rgba(130, 158, 190, 0.32);
  background-color: rgba(54, 70, 90, 0.72);
  background-image: none;
  box-shadow: none;
  color: #ECF2F8;
  font-size: 12px;
  font-weight: 500;
}
button.cobalt-drawer-btn:hover {
  background-color: rgba(78, 100, 126, 0.85);
}
button.cobalt-drawer-btn.primary {
  background-color: #4A89F3;
  border-color: #6EACFA;
  color: #F6FAFF;
}
button.cobalt-drawer-btn.primary:hover {
  background-color: #6EACFA;
}

button.cobalt-drawer-footer {
  padding: 8px 6px 2px;
  border: none;
  background-color: transparent;
  background-image: none;
  box-shadow: none;
  color: #6EACFA;
  font-size: 12.5px;
  font-weight: 500;
}
button.cobalt-drawer-footer:hover {
  color: #ECF2F8;
  background-color: transparent;
}

.cobalt-event-item {
  padding: 7px 9px;
  margin-bottom: 6px;
  border-radius: 8px;
  background-color: rgba(34, 46, 62, 0.62);
  border: 1px solid rgba(120, 148, 180, 0.18);
}
.cobalt-event-kind {
  font-size: 10.5px;
  font-weight: 600;
  color: #38BDF8;
}
.cobalt-event-target {
  font-size: 11.5px;
  color: #DCE7F4;
}
.cobalt-event-meta {
  font-size: 10.5px;
  color: #8CA0B6;
}

switch.cobalt-switch {
  background-color: rgba(64, 80, 100, 0.75);
  border-radius: 999px;
}
switch.cobalt-switch:checked {
  background-color: #34D399;
}
`
