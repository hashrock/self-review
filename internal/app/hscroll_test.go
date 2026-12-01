package app

import (
	"strings"
	"testing"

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
			var shortRow, longRow ui.Rect
			note := func(i int, e ui.Element) {
				if i == 0 {
					shortRow = e.Bounds()
				} else {
					longRow = e.Bounds()
				}
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					if view == "file" {
						ui.List(c, &tb.list, len(rows), func(i int) {
							note(i, drawRow(c, rows[i], true, false))
						}).Grow(1).FillWidth().RowWidth(a.rowWidth(c, tb))
						return
					}
					ui.Column(c).FillWidth().Clip().Children(func() {
						ui.ScrollHorizontal(c).FillWidth().Children(func() {
							ui.Column(c).Grow(1).Shrink(0).Children(func() {
								for j, r := range rows {
									note(j, drawRow(c.Key(j), r, false, false))
								}
							})
						})
					})
				})
			}, 400, 300)
			tt.Frame()
			tt.Frame()
			if longRow.W <= 400 {
				t.Fatalf("long row %v: not wider than the view", longRow)
			}
			if shortRow.W != longRow.W {
				t.Errorf("short row %v, long row %v: want them as wide", shortRow, longRow)
			}
			tt.Scroll(200, 20, 10000, 0)
			tt.Frame()
			tt.Frame()
			if right := longRow.X + longRow.W; right > 401 || right < 390 {
				t.Errorf("scrolled to the end: the long row at %v, want its end at the view's, 400", longRow)
			}
		})
	}
}
