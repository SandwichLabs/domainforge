//go:build !js

package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
)

// Theme names (config tui.theme).
const (
	ThemeAuto         = "auto"
	ThemeDark         = "dark"
	ThemeLight        = "light"
	ThemeHighContrast = "high-contrast"
	ThemeMono         = "mono"
)

// roles are the semantic colors every screen is drawn with (the Tokens
// board): a theme maps each role to a color, and mono maps none.
type roles struct {
	name    string
	text    color.Color // names, values
	muted   color.Color // metadata, unfocused titles
	accent  color.Color // focus border, active tab, keys
	success color.Color // mapped, passing, diff add
	warning color.Color // warnings, dirty, events
	err     color.Color // errors, diff remove
	cursor  color.Color // selected row background
	border  color.Color // unfocused borders and rules
	ground  color.Color // screen background: text on accent chips
	mono    bool
}

var (
	darkRoles = roles{
		name: ThemeDark, text: lipgloss.Color("#D5DAE3"), muted: lipgloss.Color("#8E97A8"),
		accent: lipgloss.Color("#7FB0FF"), success: lipgloss.Color("#86C98E"), warning: lipgloss.Color("#F0A860"),
		err: lipgloss.Color("#F58A8A"), cursor: lipgloss.Color("#1E2A44"), border: lipgloss.Color("#343B48"),
		ground: lipgloss.Color("#0F1217"),
	}
	// Light is derived from the dark roles for a light terminal: the same
	// hues, darkened until they read on white.
	lightRoles = roles{
		name: ThemeLight, text: lipgloss.Color("#1A1F29"), muted: lipgloss.Color("#566070"),
		accent: lipgloss.Color("#2156C4"), success: lipgloss.Color("#17702F"), warning: lipgloss.Color("#9A5B00"),
		err: lipgloss.Color("#CC0000"), cursor: lipgloss.Color("#DCE6F8"), border: lipgloss.Color("#C5CBD5"),
		ground: lipgloss.Color("#FFFFFF"),
	}
	// High contrast keeps every role at full strength on black, with the
	// signal yellow of the web theme as the accent: text and muted reach
	// 7:1 (WCAG AAA) and the signal colors 4.5:1, on the ground and on the
	// cursor row (TestThemes_Contrast).
	highContrastRoles = roles{
		name: ThemeHighContrast, text: lipgloss.Color("#FFFFFF"), muted: lipgloss.Color("#D0D0D0"),
		accent: lipgloss.Color("#FFD700"), success: lipgloss.Color("#5CFF7A"), warning: lipgloss.Color("#FFB000"),
		err: lipgloss.Color("#FF7070"), cursor: lipgloss.Color("#303030"), border: lipgloss.Color("#9A9A9A"),
		ground: lipgloss.Color("#000000"),
	}
	// Mono uses no color at all: bold, faint and reverse carry the roles,
	// and every state already has a glyph.
	monoRoles = roles{name: ThemeMono, mono: true}
)

// themeRoles returns the roles for a theme name; auto is resolved by the
// caller from the terminal's background.
func themeRoles(name string, dark bool) roles {
	switch name {
	case ThemeDark:
		return darkRoles
	case ThemeLight:
		return lightRoles
	case ThemeHighContrast:
		return highContrastRoles
	case ThemeMono:
		return monoRoles
	}
	if dark {
		return darkRoles
	}
	return lightRoles
}

// styles are the lipgloss styles built from a theme's roles.
type styles struct {
	r                                         roles
	text, muted, accent, success, warning, er lipgloss.Style
	bold, title, focusTitle                   lipgloss.Style
	cursor, activeTab, key                    lipgloss.Style
	border, focusBorder                       lipgloss.Style
	link                                      lipgloss.Style
	chip                                      map[string]lipgloss.Style
}

func newStyles(r roles) styles {
	s := lipgloss.NewStyle()
	st := styles{r: r, chip: map[string]lipgloss.Style{}}
	if r.mono {
		st.text, st.muted, st.accent = s, s.Faint(true), s.Bold(true)
		st.success, st.warning, st.er = s, s.Bold(true), s.Bold(true)
		st.bold, st.title, st.focusTitle = s.Bold(true), s.Faint(true), s.Bold(true)
		st.cursor, st.activeTab, st.key = s.Reverse(true), s.Reverse(true).Bold(true), s.Bold(true)
		st.border, st.focusBorder = s.Faint(true), s.Bold(true)
		st.link = s.Underline(true)
		for _, m := range modes {
			st.chip[m] = s.Reverse(true).Bold(true)
		}
		return st
	}
	st.text = s.Foreground(r.text)
	st.muted = s.Foreground(r.muted)
	st.accent = s.Foreground(r.accent)
	st.success = s.Foreground(r.success)
	st.warning = s.Foreground(r.warning)
	st.er = s.Foreground(r.err)
	st.bold = s.Foreground(r.text).Bold(true)
	st.title = s.Foreground(r.muted)
	st.focusTitle = s.Foreground(r.accent).Bold(true)
	st.cursor = s.Background(r.cursor).Foreground(r.text)
	st.activeTab = s.Background(r.accent).Foreground(r.ground).Bold(true)
	st.key = s.Foreground(r.accent).Bold(true)
	st.border = s.Foreground(r.border)
	st.focusBorder = s.Foreground(r.accent)
	st.link = s.Foreground(r.accent).Underline(true)
	chips := map[string]color.Color{modeNormal: r.success, modeInsert: r.accent, modeFilter: r.warning, modeConfirm: r.err, modePalette: r.accent}
	for m, c := range chips {
		st.chip[m] = s.Background(c).Foreground(r.ground).Bold(true)
	}
	return st
}

// glyphs are the state glyphs, with the ASCII fallbacks of the Tokens board
// for terminals without good Unicode.
type glyphs struct {
	ascii                                    bool
	aggregate, entity, value, event, service string
	mapped, cursor, initial, terminal, guard string
	errG, warn, dirty                        string
	native, extension, docs                  string
	check, ref, ellipsis, dash, dot, arrow   string
	draft, dropped                           string
	updown, lchoice, rchoice, times          string
	upKey, downKey                           string
	barOn, barOff, branch, crumb, prompt     string
	instance, interrupt, imported            string
	// a rule trace's nodes: decided, skipped, erred; a node folded, unfolded
	traceDecided, traceSkip, traceErr string
	foldShut, foldOpen                string
	spinner                           []string
	// box drawing: rounded, and doubled for the focused panel in mono
	h, v, tl, tr, bl, br       string
	fh, fv, ftl, ftr, fbl, fbr string
}

var unicodeGlyphs = glyphs{
	aggregate: "◆", entity: "●", value: "○", event: "↯", service: "⚙",
	mapped: "⇄", cursor: "▸", initial: "▸", terminal: "◉", guard: "λ",
	errG: "✖", warn: "⚠", dirty: "●",
	native: "✓", extension: "~", docs: "✎",
	check: "✓", ref: "→", ellipsis: "…", dash: "—", dot: "·", arrow: "→",
	draft: "·", dropped: "−",
	updown: "↑↓", lchoice: "‹", rchoice: "›", times: "×", upKey: "↑", downKey: "↓",
	barOn: "█", barOff: "░", branch: "└ ", crumb: "›", prompt: "❯",
	instance: "◇", interrupt: "⌁", imported: "⇲",
	traceDecided: "●", traceSkip: "−", traceErr: "✖", foldShut: "▸", foldOpen: "▾",
	spinner: []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"},
	h:       "─", v: "│", tl: "╭", tr: "╮", bl: "╰", br: "╯",
	fh: "─", fv: "│", ftl: "╭", ftr: "╮", fbl: "╰", fbr: "╯",
}

var asciiGlyphs = glyphs{
	ascii:     true,
	aggregate: "A", entity: "E", value: "V", event: "!", service: "S",
	mapped: "~>", cursor: ">", initial: ">", terminal: "@", guard: "?",
	errG: "x", warn: "!", dirty: "*",
	native: "+", extension: "~", docs: "d",
	check: "+", ref: "->", ellipsis: "...", dash: "-", dot: "-", arrow: "->",
	draft: ".", dropped: "-",
	updown: "up/down", lchoice: "<", rchoice: ">", times: "x", upKey: "up", downKey: "down",
	barOn: "#", barOff: ".", branch: "`-", crumb: ">", prompt: ">",
	instance: "o", interrupt: "%", imported: "<=",
	traceDecided: "*", traceSkip: "-", traceErr: "!", foldShut: ">", foldOpen: "v",
	spinner: []string{"|", "/", "-", "\\"},
	h:       "-", v: "|", tl: "+", tr: "+", bl: "+", br: "+",
	fh: "=", fv: "|", ftl: "+", ftr: "+", fbl: "+", fbr: "+",
}

// text puts the glyph table into UI text written with the Unicode glyphs
// (· ↑↓ × — …), so ASCII mode stays ASCII.
func (g glyphs) text(s string) string {
	if !g.ascii {
		return s
	}
	return strings.NewReplacer("·", g.dot, "↑↓", g.updown, "×", g.times, "—", g.dash, "…", g.ellipsis,
		"→", g.arrow, "✓", g.check, "⚠", g.warn, "✖", g.errG, "⇄", g.mapped, "←→", "left/right", "›", g.crumb,
		"λ", g.guard, "↯", g.event, "←", "<-", "↺", "@", "◇", g.instance, "⌁", g.interrupt).Replace(s)
}

// monoFocus gives the focused panel a doubled border in mono, where its
// accent color is gone.
func (g glyphs) monoFocus() glyphs {
	if g.ascii {
		return g
	}
	g.fh, g.fv, g.ftl, g.ftr, g.fbl, g.fbr = "═", "║", "╔", "╗", "╚", "╝"
	return g
}

// Glyph modes (config tui.glyphs); any other setting is auto.
const (
	GlyphsUnicode = "unicode"
	GlyphsASCII   = "ascii"
)

// UseASCII resolves tui.glyphs: auto picks ASCII when the locale is not
// UTF-8 or the terminal is the Linux console or dumb.
func UseASCII(setting string, getenv func(string) string) bool {
	switch setting {
	case GlyphsUnicode:
		return false
	case GlyphsASCII:
		return true
	}
	if t := getenv("TERM"); t == "linux" || t == "dumb" {
		return true
	}
	locale := ""
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := getenv(k); v != "" {
			locale = v
			break
		}
	}
	l := strings.ToLower(locale)
	return !strings.Contains(l, "utf-8") && !strings.Contains(l, "utf8")
}

// kindGlyph returns an object kind's glyph and its short code (◆ AR).
func (g glyphs) kind(kind string) (string, string) {
	switch kind {
	case "aggregate":
		return g.aggregate, "AR"
	case "entity":
		return g.entity, "E"
	case "value_object":
		return g.value, "VO"
	case "event":
		return g.event, "EV"
	case "service":
		return g.service, "SVC"
	}
	return "?", kind
}

// kindLabel is the human name of a kind.
func kindLabel(kind string) string {
	switch kind {
	case "aggregate":
		return "Aggregate root"
	case "entity":
		return "Entity"
	case "value_object":
		return "Value object"
	case "event":
		return "Domain event"
	case "service":
		return "Domain service"
	}
	return kind
}
