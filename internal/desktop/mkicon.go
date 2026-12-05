//go:build ignore

// mkicon draws Gamgee's placeholder icon, "gg" in Go Bold on a square in the
// colors of a sam window, and writes it as gamgee.svg and as a PNG of each
// size the desktop wants, gamgee-16.png to gamgee-256.png.  Every size is
// drawn from the same outlines as the SVG.
//
// It is run by go generate in this directory.  A real icon would replace its
// output, and it.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"slices"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// The picture is laid out on a square of side 256.
const (
	side   = 256
	margin = 16 // around the square
	radius = 40 // of its corners
	border = 10 // its border's width
	ink    = 168
)

var (
	borderColor = color.NRGBA{0x99, 0x99, 0x4C, 0xFF}
	backColor   = color.NRGBA{0xFF, 0xFF, 0xEA, 0xFF}
	textColor   = color.NRGBA{0x00, 0x00, 0x00, 0xFF}
)

var sizes = []int{16, 32, 48, 64, 128, 256}

// A point is a place on the square.
type point struct{ x, y float64 }

// A seg is one step of an outline: a move, a line, or a quadratic or cubic
// curve to its last point.
type seg struct {
	op  sfnt.SegmentOp
	pts []point
}

func main() {
	text := textOutline("gg")
	var svg strings.Builder
	fmt.Fprintf(&svg, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %[1]d %[2]d">`+"\n", side, side)
	fmt.Fprintf(&svg, "<!-- A placeholder, made by mkicon.go. -->\n")
	fmt.Fprintf(&svg, "<path fill=\"%s\" d=\"%s\"/>\n", hex(borderColor), svgPath(roundRect(margin, radius)))
	fmt.Fprintf(&svg, "<path fill=\"%s\" d=\"%s\"/>\n", hex(backColor), svgPath(roundRect(margin+border, radius-border)))
	fmt.Fprintf(&svg, "<path fill=\"%s\" d=\"%s\"/>\n", hex(textColor), svgPath(text))
	fmt.Fprintf(&svg, "</svg>\n")
	if err := os.WriteFile("gamgee.svg", []byte(svg.String()), 0o666); err != nil {
		log.Fatal(err)
	}

	for _, n := range sizes {
		m := image.NewRGBA(image.Rect(0, 0, n, n))
		fill(m, roundRect(margin, radius), borderColor)
		fill(m, roundRect(margin+border, radius-border), backColor)
		fill(m, text, textColor)
		var b bytes.Buffer
		if err := png.Encode(&b, m); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(fmt.Sprintf("gamgee-%d.png", n), b.Bytes(), 0o666); err != nil {
			log.Fatal(err)
		}
	}
}

// textOutline returns the outline of s in Go Bold, as wide as ink and
// centered on the square.
func textOutline(s string) []seg {
	f, err := sfnt.Parse(gobold.TTF)
	if err != nil {
		log.Fatal(err)
	}
	var buf sfnt.Buffer
	const ppem = fixed.Int26_6(1024 << 6)
	var segs []seg
	var x fixed.Int26_6
	for _, r := range s {
		g, err := f.GlyphIndex(&buf, r)
		if err != nil {
			log.Fatal(err)
		}
		gs, err := f.LoadGlyph(&buf, g, ppem, nil)
		if err != nil {
			log.Fatal(err)
		}
		for _, sg := range gs {
			n := map[sfnt.SegmentOp]int{sfnt.SegmentOpMoveTo: 1, sfnt.SegmentOpLineTo: 1, sfnt.SegmentOpQuadTo: 2, sfnt.SegmentOpCubeTo: 3}[sg.Op]
			out := seg{op: sg.Op}
			for _, a := range sg.Args[:n] {
				out.pts = append(out.pts, point{float64(a.X+x) / 64, float64(a.Y) / 64})
			}
			segs = append(segs, out)
		}
		adv, err := f.GlyphAdvance(&buf, g, ppem, font.HintingNone)
		if err != nil {
			log.Fatal(err)
		}
		x += adv
	}
	minx, miny, maxx, maxy := bounds(segs)
	k := ink / (maxx - minx)
	dx := side/2 - k*(minx+maxx)/2
	dy := side/2 - k*(miny+maxy)/2
	for i := range segs {
		for j, p := range segs[i].pts {
			segs[i].pts[j] = point{k*p.x + dx, k*p.y + dy}
		}
	}
	return segs
}

// bounds returns the smallest rectangle that holds the outline.  A curve's
// control points may lie outside it, so the curves are followed.
func bounds(segs []seg) (minx, miny, maxx, maxy float64) {
	minx, miny, maxx, maxy = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	var cur point
	for _, s := range segs {
		ps := append([]point{cur}, s.pts...)
		if s.op == sfnt.SegmentOpMoveTo {
			ps = ps[1:]
		}
		const steps = 256
		for i := 0; i <= steps; i++ {
			p := bezier(ps, float64(i)/steps)
			minx, miny, maxx, maxy = min(minx, p.x), min(miny, p.y), max(maxx, p.x), max(maxy, p.y)
		}
		cur = s.pts[len(s.pts)-1]
	}
	return
}

// bezier returns the point at t on the Bézier curve with control points ps.
func bezier(ps []point, t float64) point {
	ps = slices.Clone(ps)
	for n := len(ps) - 1; n > 0; n-- {
		for i := range n {
			ps[i] = point{ps[i].x + t*(ps[i+1].x-ps[i].x), ps[i].y + t*(ps[i+1].y-ps[i].y)}
		}
	}
	return ps[0]
}

// roundRect returns the outline of a square inset by in from the edges of
// the picture, with corners of radius r.
func roundRect(in, r float64) []seg {
	const c = 0.5522847498 // puts a cubic's control points on a quarter circle
	lo, hi := in, side-in
	cubic := func(x0, y0, x1, y1, x, y float64) seg {
		return seg{sfnt.SegmentOpCubeTo, []point{{x0, y0}, {x1, y1}, {x, y}}}
	}
	line := func(x, y float64) seg { return seg{sfnt.SegmentOpLineTo, []point{{x, y}}} }
	return []seg{
		{sfnt.SegmentOpMoveTo, []point{{lo + r, lo}}},
		line(hi-r, lo),
		cubic(hi-r+c*r, lo, hi, lo+r-c*r, hi, lo+r),
		line(hi, hi-r),
		cubic(hi, hi-r+c*r, hi-r+c*r, hi, hi-r, hi),
		line(lo+r, hi),
		cubic(lo+r-c*r, hi, lo, hi-r+c*r, lo, hi-r),
		line(lo, lo+r),
		cubic(lo, lo+r-c*r, lo+r-c*r, lo, lo+r, lo),
	}
}

func svgPath(segs []seg) string {
	var b strings.Builder
	for _, s := range segs {
		if s.op == sfnt.SegmentOpMoveTo && b.Len() > 0 {
			b.WriteString("Z")
		}
		b.WriteString(map[sfnt.SegmentOp]string{sfnt.SegmentOpMoveTo: "M", sfnt.SegmentOpLineTo: "L", sfnt.SegmentOpQuadTo: "Q", sfnt.SegmentOpCubeTo: "C"}[s.op])
		for i, p := range s.pts {
			if i > 0 {
				b.WriteString(" ")
			}
			fmt.Fprintf(&b, "%s %s", num(p.x), num(p.y))
		}
	}
	b.WriteString("Z")
	return b.String()
}

// num writes v with no more digits than the picture needs.
func num(v float64) string {
	s := strings.TrimRight(fmt.Sprintf("%.2f", v), "0")
	return strings.TrimSuffix(s, ".")
}

func hex(c color.NRGBA) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

// fill paints the inside of the outline in c, scaled from the square of side
// 256 to the size of m.
func fill(m *image.RGBA, segs []seg, c color.NRGBA) {
	n := m.Bounds().Dx()
	k := float32(n) / side
	z := vector.NewRasterizer(n, n)
	f := func(p point) (float32, float32) { return k * float32(p.x), k * float32(p.y) }
	for _, s := range segs {
		switch s.op {
		case sfnt.SegmentOpMoveTo:
			z.ClosePath()
			z.MoveTo(f(s.pts[0]))
		case sfnt.SegmentOpLineTo:
			z.LineTo(f(s.pts[0]))
		case sfnt.SegmentOpQuadTo:
			bx, by := f(s.pts[0])
			cx, cy := f(s.pts[1])
			z.QuadTo(bx, by, cx, cy)
		case sfnt.SegmentOpCubeTo:
			bx, by := f(s.pts[0])
			cx, cy := f(s.pts[1])
			dx, dy := f(s.pts[2])
			z.CubeTo(bx, by, cx, cy, dx, dy)
		}
	}
	z.ClosePath()
	z.Draw(m, m.Bounds(), image.NewUniform(c), image.Point{})
}
