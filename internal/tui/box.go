//go:build !js

package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Every zone of the frame renders to lines of exactly its width, so zones
// join and overlays splice without measuring again.

// width is the display width of a styled string.
func width(s string) int { return ansi.StringWidth(s) }

// fit truncates s (styled) to w cells, ending in the ellipsis glyph when
// cut, and pads it with spaces to exactly w.
func fit(s string, w int, ell string) string {
	if w <= 0 {
		return ""
	}
	if width(s) > w {
		if width(ell) >= w {
			ell = ""
		}
		s = ansi.Truncate(s, w, ell)
	}
	if n := w - width(s); n > 0 {
		s += strings.Repeat(" ", n)
	}
	return s
}

// truncMid shortens s to w cells with ell in the middle, so both ends
// stay visible: the tail keeps num/den of the cells left after ell (a path
// passes 2, 3 so its file name shows; a name 1, 2). It is cut by display
// width, never by rune or byte, so a wide rune at a cut is dropped whole;
// at most width ell+2 it cuts on the right instead.
func truncMid(s string, w int, ell string, num, den int) string {
	sw, ew := ansi.StringWidth(s), ansi.StringWidth(ell)
	if sw <= w {
		return s
	}
	if w <= ew+2 {
		return truncRight(s, w, ell)
	}
	keep := w - ew
	head := ansi.Truncate(s, keep-keep*num/den, "")
	room := keep - ansi.StringWidth(head)
	cut := sw - room
	tail := ansi.TruncateLeft(s, cut, "")
	for ansi.StringWidth(tail) > room && cut < sw { // a wide rune at the cut: cut it whole
		cut++
		tail = ansi.TruncateLeft(s, cut, "")
	}
	return head + ell + tail
}

// truncPath is truncMid for a path: the file name stays visible.
func truncPath(s string, w int, ell string) string { return truncMid(s, w, ell, 2, 3) }

// spread puts left and right on one line of width w, right-aligned; left
// is cut first when they do not fit.
func spread(left, right string, w int, ell string) string {
	rw := width(right)
	if rw >= w {
		return fit(right, w, ell)
	}
	return fit(left, w-rw-1, ell) + " " + right
}

// panel is a bordered box: a title in the top border, an optional right
// label (count or scroll position) and content lines.
type panel struct {
	title, right string
	lines        []string
	focused      bool
}

// render draws the panel at w×h.
func (p panel) render(st styles, g glyphs, w, h int) []string {
	if w < 4 || h < 2 {
		return blank(w, h)
	}
	bs, ts := st.border, st.title
	h1, v, tl, tr, bl, br := g.h, g.v, g.tl, g.tr, g.bl, g.br
	if p.focused {
		bs, ts = st.focusBorder, st.focusTitle
		h1, v, tl, tr, bl, br = g.fh, g.fv, g.ftl, g.ftr, g.fbl, g.fbr
	}
	inner := w - 2
	title := p.title
	right := p.right
	// The top border: ╭─[1] Contexts ───── 1/3─╮
	avail := inner - 2
	if right != "" && width(right)+4 < avail {
		avail -= width(right) + 2
	} else {
		right = ""
	}
	if width(title) > avail {
		title = ansi.Truncate(title, avail, g.ellipsis)
	}
	top := bs.Render(tl+h1) + ts.Render(title)
	fill := inner - 1 - width(title)
	if right != "" {
		fill -= width(right) + 2
	}
	top += bs.Render(strings.Repeat(h1, max(fill, 0)))
	if right != "" {
		top += " " + ts.Render(right) + " "
	}
	top += bs.Render(tr)
	out := make([]string, 0, h)
	out = append(out, fit(top, w, ""))
	for i := range h - 2 {
		line := ""
		if i < len(p.lines) {
			line = p.lines[i]
		}
		out = append(out, bs.Render(v)+fit(line, inner, g.ellipsis)+bs.Render(v))
	}
	out = append(out, bs.Render(bl+strings.Repeat(h1, inner)+br))
	return out
}

// blank is h empty lines of width w.
func blank(w, h int) []string {
	out := make([]string, max(h, 0))
	for i := range out {
		out[i] = strings.Repeat(" ", max(w, 0))
	}
	return out
}

// hjoin puts columns of lines side by side; each column's lines already
// have the column's width, and short columns are padded with blanks.
func hjoin(cols ...[]string) []string {
	h := 0
	for _, c := range cols {
		h = max(h, len(c))
	}
	out := make([]string, h)
	for _, c := range cols {
		cw := 0
		if len(c) > 0 {
			cw = width(c[0])
		}
		for i := range h {
			if i < len(c) {
				out[i] += c[i]
			} else {
				out[i] += strings.Repeat(" ", cw)
			}
		}
	}
	return out
}

// overlay splices box (lines of equal width) into base at column x, row y.
func overlay(base, box []string, x, y int) []string {
	out := append([]string{}, base...)
	for i, line := range box {
		row := y + i
		if row < 0 || row >= len(out) {
			continue
		}
		bw := width(out[row])
		lw := width(line)
		if x >= bw {
			continue
		}
		if x+lw > bw {
			line = ansi.Truncate(line, bw-x, "")
			lw = width(line)
		}
		out[row] = ansi.Cut(out[row], 0, x) + line + ansi.Cut(out[row], x+lw, bw)
	}
	return out
}

// dialog renders a centered box: title in the border, lines inside.
func dialog(st styles, g glyphs, title string, lines []string, w int) []string {
	return panel{title: " " + title + " ", lines: append([]string{""}, append(lines, "")...), focused: true}.
		render(st, g, w, len(lines)+4)
}

// pad indents a line by n spaces.
func pad(n int) string { return strings.Repeat(" ", max(n, 0)) }

// wrap breaks plain text (cleaned of controls) to lines of at most w cells.
func wrap(s string, w int) []string {
	if w <= 0 {
		return nil
	}
	var out []string
	for _, para := range strings.Split(clean(s), "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		out = append(out, strings.Split(lipgloss.Wrap(para, w, ""), "\n")...)
	}
	return out
}
