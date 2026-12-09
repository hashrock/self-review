package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/hashrock/self-review/internal/repo"
)

// codeRow is a line of a diff, ready to draw: plain rows of text, so that
// they sit in the guide's selection and right-click menu, and the window
// knows which line the pointer is on.
type codeRow struct {
	typ      repo.LineType
	old, new int // file lines, 0 on the side the line is not in
	spans    []ui.Span
}

// side is the side a thread about the row is on: the new one, unless the
// line was deleted.
func (r codeRow) side() (editor.DiffSide, int) {
	if r.typ == repo.Del {
		return editor.DiffOld, r.old
	}
	return editor.DiffNew, r.new
}

// codeRows colors lines of a whole-file diff in the file's language. Each
// side is tokenized in order, so a comment or string that spans lines
// stays colored.
func codeRows(path string, lines []repo.Line, idx []int) []codeRow {
	var tok editor.Tokenizer
	if l := editor.LanguageFor(path); l != nil {
		tok = l.Tokenizer
	}
	var oldState, newState uint64
	var buf []editor.Token
	rows := make([]codeRow, 0, len(idx))
	for _, i := range idx {
		l := lines[i]
		r := codeRow{typ: l.Type, old: l.Old, new: l.New}
		if tok == nil {
			r.spans = []ui.Span{{Text: l.Text}}
		} else {
			state := &newState
			if l.Type == repo.Del {
				state = &oldState
			}
			buf, *state = tok.Tokenize(l.Text, *state, buf[:0])
			if l.Type == repo.Context {
				oldState = newState
			}
			r.spans = spansOf(l.Text, buf)
		}
		rows = append(rows, r)
	}
	return rows
}

func spansOf(text string, toks []editor.Token) []ui.Span {
	var spans []ui.Span
	prev := 0
	for _, t := range toks {
		end := min(t.End, len(text))
		if end <= prev {
			continue
		}
		sp := ui.Span{Text: text[prev:end]}
		if int(t.Kind) < len(codeTheme.Tokens) {
			sp.Style = tokenStyles[t.Kind]
		}
		spans = append(spans, sp)
		prev = end
	}
	if prev < len(text) {
		spans = append(spans, ui.Span{Text: text[prev:]})
	}
	if len(spans) == 0 {
		spans = []ui.Span{{Text: " "}}
	}
	return spans
}

// tokenStyles are the looks of the kinds of tokens, made once.
var tokenStyles = func() []s.Attr {
	out := make([]s.Attr, len(codeTheme.Tokens))
	for k, st := range codeTheme.Tokens {
		var attrs []s.Attr
		if st.Color.IsSet() {
			attrs = append(attrs, s.TextColor(st.Color))
		}
		if st.Italic {
			attrs = append(attrs, s.Italic(true))
		}
		if st.Bold {
			attrs = append(attrs, s.FontWeight(s.Semibold))
		}
		out[k] = s.Of(attrs...)
	}
	return out
}()

// codeFont, codeSize and codeLineHeight set the code's text, a little
// larger than the defaults, for reading.
const (
	codeFont       = "monospace"
	codeSize       = 13.5
	codeLineHeight = 1.6
)

var (
	addedTint   = s.Background(codeTheme.Added.Alpha(0.13))
	deletedTint = s.Background(codeTheme.Deleted.Alpha(0.11))
	focusTint   = s.Background(s.RGBA(113, 113, 122, 0.10))
	rowLook     = s.Of(s.Width(s.Fill), s.Align(s.Baseline), s.PaddingX(14))
	numberLook  = s.Of(s.Font(codeFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(44), s.TextAlign(s.End), s.MarginEnd(14))
	codeLook    = s.Of(s.Font(codeFont), s.FontSize(codeSize), s.LineHeight(codeLineHeight), s.NoWrap(true), s.TabSize(4))
	markLook    = s.Of(s.Direction(s.Horizontal), s.PaddingX(14), s.PaddingY(4), s.Gap(6), s.Cursor(s.CursorPointer), s.Width(s.Fill), s.Hover(s.Background(s.Palette.SurfaceHover)))
)

// drawRow draws a code row: tinted by its change, with line numbers when
// numbered, and focused (as a range opened from the guide) in gray.
func drawRow(r codeRow, numbered, focused bool) ui.Element {
	tint := s.Attr{}
	switch {
	case r.typ == repo.Add:
		tint = addedTint
	case r.typ == repo.Del:
		tint = deletedTint
	case focused:
		tint = focusTint
	}
	return ui.Row().Style(rowLook, tint).Children(func() {
		if numbered {
			n := ""
			if r.typ == repo.Del {
				n = fmt.Sprint(r.old)
			} else if r.new > 0 {
				n = fmt.Sprint(r.new)
			}
			ui.Text(n).Unselectable().Style(numberLook)
		}
		ui.Spans(r.spans).Style(codeLook)
	})
}

// threadMark is the row under a line that has a conversation: click it to
// open the conversation.
func (a *App) threadMark(th *thread) {
	ui.Row().Style(markLook).OnClick(func() { a.focusThread(th) }).Children(func() {
		ui.Text(func() string {
			th.msgsRev.Get()
			n := 0
			for _, m := range th.msgs {
				if m.user {
					n++
				}
			}
			return fmt.Sprintf("💬 %s · %d", th.label, n)
		}).Unselectable().Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
}

// threadsOn indexes the threads on lines of path by where they end.
func (a *App) threadsOn(path string) map[[2]int][]*thread {
	out := map[[2]int][]*thread{}
	for _, th := range a.viewThreads() {
		if th.kind == threadLine && th.path == path {
			k := [2]int{int(th.side), th.end}
			out[k] = append(out[k], th)
		}
	}
	return out
}

func rowKey(r codeRow) [2]int {
	side, n := r.side()
	return [2]int{int(side), n}
}

// rowWidth is how wide the file's rows are as drawRow numbers them: its
// longest line's, so that the list scrolls sideways to show all of it.
func (a *App) rowWidth(tb *tab) float32 {
	if tb.rowWidth == 0 {
		longest, cols := "", 0
		for _, r := range tb.rows {
			var b strings.Builder
			for _, sp := range r.spans {
				b.WriteString(sp.Text)
			}
			line := expandTabs(b.String(), 4)
			if n := len([]rune(line)); n > cols {
				longest, cols = line, n
			}
		}
		w := ui.ShapeText(longest, s.Of(s.Font(codeFont), s.FontSize(codeSize)), 0).Width
		// Padding 14 each side, the line number's 44 and its margin 14.
		tb.rowWidth = w + 14 + 44 + 14 + 14 + 1
	}
	return tb.rowWidth
}

// expandTabs puts spaces for tabs, to stops every size columns.
func expandTabs(s string, size int) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := size - col%size
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}
