package app

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hashrock/self-review/internal/repo"
)

// TestLongLinesScrollSideways checks that a line wider than its view
// scrolls into it, in a guide's excerpt and in the file view, rather than
// being cut off.
func TestLongLinesScrollSideways(t *testing.T) {
	long := "x := 1 // " + strings.Repeat("long ", 60) + "END"
	rows := []codeRow{
		{typ: repo.Context, new: 1, spans: []ui.Span{{Text: "short"}}},
		{typ: repo.Add, new: 2, spans: []ui.Span{{Text: long}}},
	}
	for _, view := range []string{"excerpt", "file"} {
		t.Run(view, func(t *testing.T) {
			a := &App{}
			tb := &tab{rows: rows}
			var short, long ui.Element
			note := func(i int, e ui.Element) {
				if i == 0 {
					short = e
				} else {
					long = e
				}
			}
			tt := ui.NewTester(func() {
				ui.Column().Style(fill).Children(func() {
					if view == "file" {
						ui.List([]int{0, 1}, func(i int) int { return i }, func(i int, _ ui.ListRow) {
							note(i, drawRow(rows[i], true, false))
						}).Style(s.Grow(1), fillWidth).RowWidth(a.rowWidth(tb))
						return
					}
					ui.Column().Style(fillWidth, s.Overflow(s.Clip)).Children(func() {
						ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), fillWidth).Children(func() {
							ui.Column().Style(s.Grow(1), s.NoShrink(true)).Children(func() {
								for j, r := range rows {
									note(j, drawRow(r, false, false))
								}
							})
						})
					})
				})
			}, 400, 300)
			tt.Frame()
			tt.Frame()
			shortRow, longRow := short.Bounds(), long.Bounds()
			if longRow.W <= 400 {
				t.Fatalf("long row %v: not wider than the view", longRow)
			}
			if shortRow.W != longRow.W {
				t.Errorf("short row %v, long row %v: want them as wide", shortRow, longRow)
			}
			tt.Scroll(ui.Point{X: 200, Y: 20}, 10000, 0)
			tt.Frame()
			tt.Frame()
			longRow = long.Bounds()
			if right := longRow.X + longRow.W; right > 401 || right < 390 {
				t.Errorf("scrolled to the end: the long row at %v, want its end at the view's, 400", longRow)
			}
		})
	}
}
