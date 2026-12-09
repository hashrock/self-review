package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/hashrock/self-review/internal/config"
	"github.com/hashrock/self-review/internal/guide"
	"github.com/hashrock/self-review/internal/repo"
	"github.com/hashrock/self-review/internal/review"
)

// Looks used in several places.
var (
	fill      = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	fillWidth = s.Width(s.Fill)
	muted     = s.TextColor(s.Palette.TextMuted)
	danger    = s.TextColor(s.Palette.Danger)
	bold      = s.FontWeight(s.Bold)
	pointer   = s.Cursor(s.CursorPointer)
	oneLine   = s.SingleLine(true)
	centered  = s.Align(s.Center)
	// tabLook is a tab of the right pane's bar; tabChosen the one showing.
	tabLook   = s.Of(s.Direction(s.Horizontal), s.Gap(6), centered, s.PaddingX(10), s.PaddingY(4), s.Radius(6), pointer, s.BorderWidth(1), s.BorderColor(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)))
	tabChosen = s.Of(s.Background(s.Palette.Background), s.BorderColor(s.Palette.Border), s.Hover(s.Background(s.Palette.Background)))
)

// tabStyle is the look of a tab, chosen or not.
func tabStyle(chosen bool) s.Attr {
	if chosen {
		return s.Of(tabLook, tabChosen)
	}
	return tabLook
}

// rowBackground marks the row of the file showing.
func rowBackground(on bool) s.Attr {
	if on {
		return s.Background(s.Palette.SurfaceHover)
	}
	return s.Attr{}
}

// View makes the window: once, as it opens; what it shows then follows the
// App's revisions.
func (a *App) View() {
	ui.Current().SetTheme(readingTheme)
	ui.DynamicOn(func() bool {
		a.rev.page.Get()
		return a.ws != nil
	}, func(review bool) {
		if review {
			a.reviewView()
		} else {
			a.welcomeView()
		}
	})
}

// reviewView is the window of a repository being reviewed.
func (a *App) reviewView() {
	ui.Shortcut(0, ui.KeyR, a.reload)
	ui.Shortcut(0, ui.KeyC, a.toggleRight)
	ui.Shortcut(0, ui.KeyBracketLeft, func() { a.step(-1) })
	ui.Shortcut(0, ui.KeyBracketRight, func() { a.step(1) })
	ui.Shortcut(0, ui.KeyV, func() {
		if a.active >= 0 {
			if f := a.file(a.tabs[a.active].path); f != nil {
				a.setViewed(f, !f.Viewed)
			}
		}
	})

	ui.Column().Style(fill, s.Background(s.Palette.Background)).
		// Another repository dropped anywhere opens in its own window.
		OnFileDrop(func(files []string) {
			if len(files) > 0 && a.openDir != nil {
				a.openDir(files[0])
			}
		}).
		Children(func() {
			a.topBar()
			ui.Divider()
			ui.DynamicOn(func() bool {
				a.rev.pane.Get()
				return a.rightOpen
			}, func(right bool) {
				if right {
					ui.SplitPercent(a.split, a.leftPane, a.rightPane).Style(s.Grow(1), fillWidth)
				} else {
					a.leftPane()
				}
			})
		})
}

// welcomeView is the window of an app opened without a repository: a place
// to drop one, or to choose it.
func (a *App) welcomeView() {
	over := ui.NewSignal(false)
	ui.Column().Style(fill, s.Background(s.Palette.Background), s.Justify(s.Center), centered, s.Padding(32)).
		OnFileDragOver(over.Set).
		OnFileDrop(func(files []string) {
			over.Set(false)
			if len(files) > 0 && a.openDir != nil {
				a.openDir(files[0])
			}
		}).
		Children(func() {
			ui.Column().Style(s.Width(520), s.Padding(40, 32), s.Gap(14), s.Radius(16), centered, s.BorderWidth(2),
				s.Background(func() s.Color {
					if over.Get() {
						return s.Palette.SurfaceHover
					}
					return s.Palette.Surface
				}),
				s.BorderColor(func() s.Color {
					if over.Get() {
						return s.Palette.TextMuted
					}
					return s.Palette.Border
				})).Children(func() {
				ui.Text("self-review").Style(s.FontSize(26), bold)
				ui.Text(a.tx.DropHere).Style(s.FontSize(15), muted, s.TextAlign(s.Center))
				ui.Button(a.tx.OpenFolder).OnClick(func() {
					if dir := a.chooseFolder(); dir != "" && a.openDir != nil {
						a.openDir(dir)
					}
				})
				ui.Text(a.tx.OrRun).Style(s.FontSize(12), muted, s.TextAlign(s.Center))
				ui.Dynamic(func() {
					a.rev.welcome.Get()
					if a.errorMsg != "" {
						ui.Text(a.errorMsg).Style(s.FontSize(12), danger, s.TextAlign(s.Center), s.MaxWidth(440))
					}
				})
			})
			ui.Dynamic(func() {
				a.rev.welcome.Get()
				if len(a.recent) > 0 {
					a.recentList()
				}
				if a.cli.needed || a.cli.message != "" {
					ui.Column().Style(s.Width(520), s.MarginY(8), s.Gap(6), centered).Children(func() {
						if a.cli.needed {
							ui.Text(a.tx.CLIHint).Style(s.FontSize(12), muted, s.TextAlign(s.Center))
							ui.Button(a.tx.InstallCLI).OnClick(a.installCLI)
						}
						if a.cli.message != "" {
							col := muted
							if a.cli.failed {
								col = danger
							}
							ui.Text(a.cli.message).Style(s.FontSize(12), col, s.TextAlign(s.Center), s.MaxWidth(500))
						}
					})
				}
			})
		})
}

// recentList lists recently opened repositories: click one to open it, ×
// to forget it.
func (a *App) recentList() {
	home, _ := os.UserHomeDir()
	ui.Column().Style(s.Width(520), s.MarginY(24), s.Gap(2)).Children(func() {
		ui.Text(a.tx.Recent).Style(s.FontSize(12), bold, muted, s.PaddingX(12), s.MarginY(4))
		for _, r := range a.recent {
			path := r.Path
			shown := path
			if home != "" && strings.HasPrefix(path, home+string(filepath.Separator)) {
				shown = "~" + path[len(home):]
			}
			ui.Row().Style(centered).Children(func() {
				// The × sits beside the clickable row, so forgetting never opens.
				ui.Row().Style(s.Gap(10), centered, s.PaddingX(12), s.PaddingY(6), s.Radius(6), s.Grow(1), pointer,
					s.Hover(s.Background(s.Palette.SurfaceHover))).
					OnClick(func() {
						if a.openDir != nil {
							a.openDir(path)
						}
					}).
					Children(func() {
						ui.Text(filepath.Base(path)).Style(s.FontSize(13), bold)
						ui.Text(shown).TruncateStart().Style(s.FontSize(12), muted, oneLine, s.Grow(1), s.Shrink(1), s.MinWidth(0))
					})
				ui.Text("×").Style(s.FontSize(12), muted, s.Padding(6), pointer).Tooltip(a.tx.Forget).OnClick(func() {
					_ = config.RemoveRecent(path)
					a.recent = config.RecentRepos()
					bump(a.rev.welcome)
				})
			})
		}
	})
}

// viewedCount is how many of the page's files are viewed, followed by the
// bindings that read it.
func (a *App) viewedCount() (done, total int) {
	if a.page == nil {
		return 0, 0
	}
	for _, v := range a.page.viewed {
		if v.Get() {
			done++
		}
	}
	return done, len(a.page.viewed)
}

func (a *App) topBar() {
	ui.Row().Style(s.PaddingX(12), s.PaddingY(6), s.Gap(12), centered).Children(func() {
		ui.Dynamic(func() {
			a.rev.page.Get()
			// One switch: off shows the whole branch, on steps through commits.
			ui.Row().Style(s.Gap(8), centered).Children(func() {
				label := fmt.Sprintf(a.tx.CommitsMode, len(a.list))
				toggle := func() {
					if a.commitMode() {
						a.selectView(review.ViewBranch)
					} else {
						a.enterCommitMode()
					}
				}
				ui.Switch(a.mode, "").Label(label).Disabled(len(a.list) == 0 && !a.commitMode()).OnChange(toggle)
				ui.Text(label).Style(s.FontSize(13), muted, pointer).OnClick(toggle)
			})
			title := a.tx.Loading
			label := ""
			if a.page != nil {
				title = a.page.title
				cmp := a.page.loaded.Comparison
				label = a.tx.comparison(cmp.Mode, cmp.Base, cmp.Old, cmp.New, repo.Short)
			}
			ui.Text(title).Style(bold, s.FontSize(14), oneLine)
			ui.Text(label).Style(muted, s.FontSize(12), oneLine, s.Grow(1))
			if a.loading {
				ui.Text(a.tx.Loading).Style(muted, s.FontSize(12))
			}
			if a.page != nil {
				if n := len(a.page.loaded.Problems); n > 0 {
					ui.Textf(a.tx.Problems, n).Style(s.FontSize(12), s.TextColor(s.Palette.Warning)).Tooltip(strings.Join(a.page.loaded.Problems, "\n"))
				}
				ui.Button(func() string {
					done, total := a.viewedCount()
					return fmt.Sprintf(a.tx.FilesButton, done, total)
				}).Tooltip(a.tx.TogglePanel).OnClick(a.toggleRight)
			}
		})
		ui.Button("↻").Tooltip(a.tx.Reload).OnClick(a.reload)
	})
}

// entryTitle names a commit-mode entry: its subject, or the worktree's name.
func (a *App) entryTitle(e review.Entry) string {
	if e.View == review.ViewWorktree {
		return a.tx.WorktreeTitle
	}
	return e.Title
}

// commitBar steps through the commits; made anew as the view changes.
func (a *App) commitBar() {
	ui.Row().Style(s.PaddingX(12), s.PaddingY(6), s.Gap(8), centered, s.Background(s.Palette.Surface)).Children(func() {
		idx := -1
		for i, e := range a.list {
			if e.View == a.view {
				idx = i
			}
		}
		ui.Button("◀").Disabled(idx <= 0).Tooltip(a.tx.Prev).OnClick(func() { a.step(-1) })
		ui.Textf("%d / %d", idx+1, len(a.list)).Style(muted)
		if idx >= 0 {
			ui.Text(func() string {
				a.viewedCount() // the mark follows the files viewed
				e := a.list[idx]
				mark := "  "
				if e.Done() {
					mark = "✓ "
				}
				text := mark + strings.TrimSpace(e.Short+" "+a.entryTitle(e))
				if !e.HasGuide {
					text += a.tx.NoGuideMark
				}
				return text
			}).Style(oneLine, s.Grow(1)).PopoverMenu(func(m *ui.Menu) {
				for _, e := range a.list {
					view := e.View
					label := a.entryTitle(e)
					if e.Short != "" {
						label = e.Short + " " + label
					}
					if e.Done() {
						label = "✓ " + label
					}
					m.Item(label).Radio(view == a.view).OnClick(func() { a.selectView(view) })
				}
			})
		}
		ui.Button("▶").Disabled(idx < 0 || idx >= len(a.list)-1).Tooltip(a.tx.Next).OnClick(func() { a.step(1) })
	})
	ui.Divider()
}

func (a *App) leftPane() {
	ui.Column().Style(fill).Children(func() {
		ui.Dynamic(func() {
			a.rev.page.Get()
			if a.commitMode() {
				a.commitBar()
			}
		})
		// The scroll view stays as the page is made anew, keeping its place.
		ui.ScrollView().Style(s.Grow(1), fillWidth).Children(func() {
			ui.Column().Style(fillWidth, centered).Children(func() {
				// The menu is about what the pointer was over at the press.
				ui.Column().Style(s.PaddingX(48), s.PaddingY(36), s.Gap(18), fillWidth, s.MaxWidth(880)).
					OnMenuPress(func(ui.Point) { a.menuOpen = a.menuAt }).
					ContextMenu(a.guideMenu).
					Selectable().
					Children(func() {
						ui.Dynamic(func() {
							a.rev.page.Get()
							a.guideContent()
						})
					})
			})
		})
	})
}

// guideContent is the guide of the page: its prose, excerpts and related
// lines, made anew as another page loads.
func (a *App) guideContent() {
	a.menuAt = menuTarget{row: -1}
	if a.errorMsg != "" {
		ui.Text(a.errorMsg).Style(danger)
	}
	if a.page == nil {
		return
	}
	p := a.page
	if p.loaded.Guide == nil {
		ui.Column().Style(s.Padding(12), s.Gap(4), s.Background(s.Palette.Surface), s.Radius(6)).Children(func() {
			ui.Text(a.tx.NoGuide).Style(s.FontSize(13))
			ui.Text(a.tx.GuideGoesAt+p.loaded.GuidePath).Style(s.FontSize(12), muted)
		})
		ui.Text(p.title).Style(s.FontSize(22), bold)
	}
	var related []block
	flush := func() {
		if len(related) == 0 {
			return
		}
		rel := related
		related = nil
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Text(a.tx.Related).Style(s.FontSize(12), bold, muted)
			for _, r := range rel {
				ui.Row().Style(s.Gap(8)).Children(func() {
					ui.Text(r.label).Style(s.Underline(true), pointer).OnClick(func() { a.openFile(r.path, r.start, r.end) })
					ui.Text(lineLabel(r.path, r.start, r.end)).Style(s.FontSize(12), muted)
				})
			}
		})
	}
	section := "" // the ## section being shown, for the menus
	for i := range p.blocks {
		b := &p.blocks[i]
		if b.kind != guide.KindRelated {
			flush()
		}
		if b.section != "" {
			section = b.section
		}
		switch b.kind {
		case guide.KindMarkdown:
			a.prose(b.src, menuTarget{section: section, row: -1})
		case kindMessage:
			ui.Text(b.src).Style(muted, fillWidth)
		case guide.KindExcerpt:
			a.excerptView(b, section)
		case guide.KindRelated:
			related = append(related, *b)
		}
	}
	flush()
	if len(p.blocks) == 0 {
		ui.Text(a.tx.NoChanges).Style(muted)
	}
	ui.Box().Style(s.Height(240)) // room after the last line, to read it at eye level
}

// hovered has the guide's menu be about target while the pointer is over
// the element.
func (a *App) hovered(target menuTarget) func(in bool) {
	return func(in bool) {
		if in {
			a.menuAt = target
		} else if a.menuAt == target {
			a.menuAt = menuTarget{row: -1}
		}
	}
}

// prose shows markdown of the guide, whose menu is about target.
func (a *App) prose(src string, target menuTarget) {
	markdown.View(src, &a.md).Style(fillWidth).OnHover(a.hovered(target))
}

func (a *App) excerptView(b *block, section string) {
	ui.Column().Style(s.Gap(8), fillWidth).Children(func() {
		if b.src != "" {
			a.prose(b.src, menuTarget{section: section, row: -1})
		}
		ui.Row().Style(s.Gap(6), centered, s.MarginY(2)).Children(func() {
			ui.Text(b.path).Style(s.FontSize(13), muted, pointer).Tooltip(a.tx.OpenRight).OnClick(func() { a.openFile(b.path, b.start, b.end) })
			ui.Text(func() string {
				if b.open.Get() {
					return "⌄"
				}
				return "›"
			}).Style(s.FontSize(13), muted, pointer).OnClick(func() { b.open.Set(!b.open.Peek()) })
		})
		ui.Show(b.open, func() {
			if b.err != "" {
				ui.Text(b.err).Style(danger)
				return
			}
			for i, part := range b.parts {
				if i > 0 {
					ui.Text("⋯").Unselectable().Style(s.FontSize(12), muted, s.PaddingX(14))
				}
				ui.Column().Style(fillWidth, s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8), s.Overflow(s.Clip), s.PaddingY(8)).Children(func() {
					// Long lines scroll sideways, with a scroll bar a mouse can
					// drag, rather than being cut off at the box's edge.
					ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), fillWidth).Children(func() {
						ui.Column().Style(s.Grow(1), s.NoShrink(true)).Children(func() {
							for j, r := range part.rows {
								drawRow(r, false, false).OnHover(a.hovered(menuTarget{section: section, path: b.path, part: part, row: j}))
								a.threadMarks(b.path, r)
							}
						})
					})
				})
			}
		})
	})
}

// threadMarks are the marks of the conversations about the lines ending at
// r, following the conversations.
func (a *App) threadMarks(path string, r codeRow) {
	key := rowKey(r)
	ui.For(func() []*thread {
		a.rev.threads.Get()
		return a.threadsOn(path)[key]
	}, func(th *thread) int { return th.id }, a.threadMark)
}

// excerptMenu is the right-click menu of an excerpt's lines: about the
// line under the pointer, or the whole excerpt.
func (a *App) excerptMenu(m *ui.Menu, path string, part *excerptPart, row int, section string) {
	if row >= 0 && row < len(part.rows) {
		side, n := part.rows[row].side()
		if n > 0 {
			m.Item(fmt.Sprintf(a.tx.AskLines, lineLabel(path, n, n))).ID("ask-line").OnClick(func() { a.askLines(path, side, n, n) })
		}
	}
	if side, start, end := part.span(); start > 0 && end > start {
		m.Item(fmt.Sprintf(a.tx.AskLines, lineLabel(path, start, end))).ID("ask-excerpt").OnClick(func() { a.askLines(path, side, start, end) })
	}
	a.askItems(m, section)
	m.Separator()
	a.viewedItem(m, path)
	m.Item(a.tx.OpenRight).ID("open-right").OnClick(func() {
		_, start, end := part.span()
		a.openFile(path, start, end)
	})
}

func lineLabel(path string, start, end int) string {
	label := fmt.Sprintf("%s:%d", path, start)
	if end > start {
		label += fmt.Sprintf("-%d", end)
	}
	return label
}

// menuTarget is what the pointer is over in the guide, which its
// right-click menu is about: a section's prose, or an excerpt's lines.
type menuTarget struct {
	section string
	path    string
	part    *excerptPart
	row     int
}

// guideMenu is the guide's right-click menu: one for the whole guide, as
// its text is one selection, with items for what the pointer is over.
func (a *App) guideMenu(m *ui.Menu) {
	if t := a.menuOpen; t.part != nil {
		a.excerptMenu(m, t.path, t.part, t.row, t.section)
		return
	}
	a.proseMenu(m, a.menuOpen.section)
}

// proseMenu is the right-click menu of the guide's prose.
func (a *App) proseMenu(m *ui.Menu, section string) {
	a.askItems(m, section)
	m.Separator()
	m.EditItems()
}

func (a *App) askItems(m *ui.Menu, section string) {
	if section != "" {
		m.Item(a.tx.AskSection).ID("ask-section").OnClick(func() { a.askSection(section) })
	}
	m.Item(a.tx.AskChange).ID("ask-change").OnClick(a.askChange)
}

func (a *App) viewedItem(m *ui.Menu, path string) {
	f := a.file(path)
	if f == nil {
		return
	}
	label := a.tx.MarkViewed
	if f.Viewed {
		label = a.tx.MarkUnviewed
	}
	m.Item(label).ID("viewed").OnClick(func() { a.setViewed(f, !f.Viewed) })
}

// enterCommitMode shows the first commit not fully viewed, else the first.
func (a *App) enterCommitMode() {
	if len(a.list) == 0 {
		a.mode.Set(false)
		return
	}
	pick := a.list[0]
	for _, e := range a.list {
		if !e.Done() {
			pick = e
			break
		}
	}
	a.selectView(pick.View)
}

// viewedBox is the check box marking a file viewed, labeled when label is.
func (a *App) viewedBox(path, label string) ui.Element {
	f := a.file(path)
	if f == nil {
		return ui.Box()
	}
	sig := a.page.viewed[path]
	return ui.Checkbox(sig, label).OnChange(func() { a.setViewed(f, sig.Peek()) })
}

// fileMenu is the right-click menu of a whole file's diff.
func (a *App) fileMenu(m *ui.Menu, tb *tab) {
	if tb.menuRow >= 0 && tb.menuRow < len(tb.rows) {
		side, n := tb.rows[tb.menuRow].side()
		if n > 0 {
			m.Item(fmt.Sprintf(a.tx.AskLines, lineLabel(tb.path, n, n))).ID("ask-line").OnClick(func() { a.askLines(tb.path, side, n, n) })
		}
	}
	m.Item(a.tx.AskChange).ID("ask-change").OnClick(a.askChange)
	m.Separator()
	a.viewedItem(m, tb.path)
}

// questionsTab is the pinned first tab: the conversations with the agent.
func (a *App) questionsTab() {
	ui.Row().Style(tabStyle(a.questionsOpen)).
		OnClick(func() {
			a.questionsOpen = true
			bump(a.rev.pane)
		}).
		Children(func() {
			col := muted
			if a.questionsOpen {
				col = s.TextColor(s.Palette.Text)
			}
			ui.Text(func() string {
				a.rev.threads.Get()
				label := a.tx.Questions
				if n := len(a.viewThreads()); n > 0 {
					label = fmt.Sprintf("%s %d", label, n)
				}
				return "💬 " + label
			}).Style(s.FontSize(12), col)
		})
}

// fileTabs are the open files, as tabs: the chosen one joins the page
// below it, the others sit on the bar. Each closes with its ×.
func (a *App) fileTabs() {
	ui.Row().Style(s.Gap(2), centered).Role(ui.RoleTabList).Children(func() {
		for i, tb := range a.tabs {
			name := tb.path[strings.LastIndex(tb.path, "/")+1:]
			chosen := i == a.active && !a.questionsOpen
			ui.Row().Style(tabStyle(chosen)).Role(ui.RoleTab).Checked(chosen).Tooltip(tb.path).
				OnClick(func() { a.chooseTab(i) }).
				Children(func() {
					col := muted
					if chosen {
						col = s.TextColor(s.Palette.Text)
					}
					ui.Text(name).Style(s.FontSize(12), col)
					ui.Text("×").Style(s.FontSize(12), muted, pointer).Tooltip(a.tx.Close).OnClick(func() { a.closeTab(i) })
				})
		}
	})
}

// rightPane shows the open files or the conversations, made anew as they
// change.
func (a *App) rightPane() {
	ui.Column().Style(fill).Children(func() {
		ui.Dynamic(func() {
			a.rev.pane.Get()
			a.rev.page.Get()
			// Tab bar: the Changes toggle, then the open files.
			ui.Row().Style(s.Background(s.Palette.Surface), centered, s.Gap(2), s.PaddingX(4), s.PaddingY(4)).Children(func() {
				arrow := "▾"
				if !a.changesOpen {
					arrow = "▸"
				}
				ui.Button(func() string {
					done, total := a.viewedCount()
					return fmt.Sprintf("%s "+a.tx.ChangesTab, arrow, done, total)
				}).Tooltip(a.tx.ToggleChanges).OnClick(a.toggleChanges)
				a.questionsTab()
				a.fileTabs()
			})
			ui.Divider()
			ui.Row().Style(s.Grow(1), fillWidth).Children(func() {
				if a.changesOpen && !a.questionsOpen { // questions need the room
					a.changesList()
				}
				if a.questionsOpen {
					a.questionsPanel()
				} else {
					a.fileView()
				}
			})
		})
	})
}

func (a *App) changesList() {
	ui.ScrollView().Style(s.Width(280), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
		ui.Column().Style(s.PaddingY(4), fillWidth).Children(func() {
			if a.page == nil {
				return
			}
			if len(a.page.loaded.Files) == 0 {
				ui.Text(a.tx.NoChanges).Style(muted, s.Padding(8))
				return
			}
			activePath := ""
			if a.active >= 0 {
				activePath = a.tabs[a.active].path
			}
			for i := range a.page.loaded.Files {
				f := &a.page.loaded.Files[i]
				viewed := a.page.viewed[f.Path]
				ui.Row().Style(s.Gap(6), s.PaddingX(8), s.PaddingY(3), centered, fillWidth,
					rowBackground(f.Path == activePath)).Children(func() {
					a.viewedBox(f.Path, "").Tooltip(a.tx.Viewed)
					mark, col := "M", s.Palette.Warning
					switch f.Status {
					case "added":
						mark, col = "A", s.Palette.Success
					case "deleted":
						mark, col = "D", s.Palette.Danger
					}
					ui.Text(mark).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(col))
					ui.Text(f.Path).TruncateStart().Style(s.FontSize(12), s.Grow(1), pointer,
						s.TextColor(func() s.Color {
							if viewed.Get() {
								return s.Palette.TextMuted
							}
							return s.Palette.Text
						})).
						OnClick(func() { a.openFile(f.Path, 0, 0) })
					if f.Binary {
						ui.Text("bin").Style(s.FontSize(11), muted)
					} else {
						ui.Textf("+%d", f.Added).Style(s.FontSize(11), s.Font("monospace"), s.TextColor(s.Palette.Success))
						ui.Textf("−%d", f.Deleted).Style(s.FontSize(11), s.Font("monospace"), danger)
					}
				})
			}
		})
	})
	ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(s.Palette.Border))
}

func (a *App) fileView() {
	ui.Column().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
		if a.active < 0 || a.active >= len(a.tabs) {
			ui.Text(a.tx.PickFile).Style(muted, s.Padding(24))
			return
		}
		tb := a.tabs[a.active]
		ui.Row().Style(s.PaddingX(12), s.PaddingY(6), centered, s.Gap(8)).Children(func() {
			ui.Text(tb.path).Style(s.Font("monospace"), s.FontSize(12), s.Grow(1), oneLine)
			a.viewedBox(tb.path, a.tx.Viewed)
		})
		ui.Divider()
		if tb.err != "" {
			ui.Text(tb.err).Style(muted, s.Padding(24))
			return
		}
		tb.hover = -1
		// One item per row, then one for room after the last line, to
		// read it at eye level: the list's padding would cut its view.
		idx := make([]int, len(tb.rows)+1)
		for i := range idx {
			idx[i] = i
		}
		list := ui.List(idx, func(i int) int { return i }, func(i int, _ ui.ListRow) {
			if i == len(tb.rows) {
				ui.Box().Style(s.Height(160))
				return
			}
			r := tb.rows[i]
			n := r.new
			if r.typ == repo.Del {
				n = r.old
			}
			focused := tb.start > 0 && r.typ != repo.Del && n >= tb.start && n <= tb.end
			ui.Column().Style(fillWidth).Children(func() {
				drawRow(r, true, focused).OnHover(func(in bool) {
					if in {
						tb.hover = i
					} else if tb.hover == i {
						tb.hover = -1
					}
				})
				a.threadMarks(tb.path, r)
			})
		}).Style(s.Grow(1), fillWidth, s.PaddingTop(6)).RowWidth(a.rowWidth(tb))
		if tb.scrollTo > 0 {
			for i, r := range tb.rows {
				if r.new == tb.scrollTo {
					// Once the list is laid out, to know where the row is.
					ui.Current().Post(func() { list.ScrollTo(i, s.Center) })
					break
				}
			}
			tb.scrollTo = 0
		}
		list.OnMenuPress(func(ui.Point) { tb.menuRow = tb.hover }).
			ContextMenu(func(m *ui.Menu) { a.fileMenu(m, tb) })
	})
}
