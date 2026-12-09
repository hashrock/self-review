package app

import (
	"context"
	"fmt"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/hashrock/self-review/internal/agent"
	"github.com/hashrock/self-review/internal/repo"
)

// asker starts conversations with the reader's coding agent: a real ACP
// agent, or a fake in tests.
type asker interface {
	NewSession(ctx context.Context) (conversation, error)
	Close()
}

type conversation interface {
	Prompt(ctx context.Context, text string, on func(agent.Event)) error
}

// acpAsker runs the agent of a Spec, started at the first question.
type acpAsker struct{ c *agent.Client }

func (a acpAsker) NewSession(ctx context.Context) (conversation, error) { return a.c.NewSession(ctx) }
func (a acpAsker) Close()                                               { a.c.Close() }

// agentHolder starts the agent once, when the first question needs it, and
// ends it with the window.
type agentHolder struct {
	mu    sync.Mutex
	start func(ctx context.Context) (asker, error)
	a     asker
}

func (h *agentHolder) get(ctx context.Context) (asker, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.a == nil {
		a, err := h.start(ctx)
		if err != nil {
			return nil, err
		}
		h.a = a
	}
	return h.a, nil
}

func (h *agentHolder) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.a != nil {
		h.a.Close()
		h.a = nil
	}
}

type threadKind int

const (
	threadChange  threadKind = iota // the change as a whole
	threadSection                   // a section of the guide
	threadLine                      // lines of a file
)

// thread is one conversation with the agent, about the change, a section of
// the guide, or some lines. Only the main thread touches it.
type thread struct {
	id      int
	view    string
	kind    threadKind
	label   string
	section string
	path    string
	side    editor.DiffSide
	start   int // file lines, from 1
	end     int
	msgs    []*message
	msgsRev *ui.Signal[int] // bumped as a message is added
	draft   *ui.Signal[string]
	busy    *ui.Signal[bool]
	conv    conversation
	cancel  context.CancelFunc
	focus   bool // bring into view and focus its input as it shows
}

// message is a question, or an answer as it comes in.
type message struct {
	id     int // its index in the thread
	user   bool
	text   *ui.Signal[string]
	tools  *ui.Signal[[]string]
	denied *ui.Signal[[]string] // what the agent asked to do and was refused
	err    *ui.Signal[string]
	done   *ui.Signal[bool] // the answer is complete
}

func (th *thread) addMessage(user bool, text string) *message {
	m := &message{
		id: len(th.msgs), user: user,
		text:   ui.NewSignal(text),
		tools:  ui.NewSignalFunc[[]string](nil, nil),
		denied: ui.NewSignalFunc[[]string](nil, nil),
		err:    ui.NewSignal(""),
		done:   ui.NewSignal(user),
	}
	th.msgs = append(th.msgs, m)
	bump(th.msgsRev)
	return m
}

// setAgent chooses the agent questions go to.
func (a *App) setAgent(spec agent.Spec) {
	if a.agents != nil {
		a.agents.close()
	}
	a.agentTitle = spec.Title
	ws := a.ws
	a.agents = &agentHolder{start: func(ctx context.Context) (asker, error) {
		c, err := agent.Start(ctx, spec, ws.Repo.Root)
		if err != nil {
			return nil, err
		}
		return acpAsker{c}, nil
	}}
}

func (a *App) viewThreads() []*thread {
	var out []*thread
	for _, th := range a.threads {
		if th.view == a.view {
			out = append(out, th)
		}
	}
	return out
}

// newThread opens a conversation and shows it, or the one already about
// the same thing.
func (a *App) newThread(th thread) *thread {
	for _, old := range a.viewThreads() {
		if old.kind == th.kind && old.kind != threadChange && old.section == th.section &&
			old.path == th.path && old.side == th.side && old.start == th.start && old.end == th.end {
			a.focusThread(old)
			return old
		}
	}
	a.threadSeq++
	th.id, th.view = a.threadSeq, a.view
	th.msgsRev, th.draft, th.busy = ui.NewSignal(0), ui.NewSignal(""), ui.NewSignal(false)
	t := &th
	a.threads = append(a.threads, t)
	bump(a.rev.threads)
	a.focusThread(t)
	return t
}

func (a *App) focusThread(th *thread) {
	a.questionsOpen, a.rightOpen = true, true
	th.focus = true
	bump(a.rev.pane)
}

func (a *App) deleteThread(th *thread) {
	if th.cancel != nil {
		th.cancel()
	}
	for i, t := range a.threads {
		if t == th {
			a.threads = append(a.threads[:i], a.threads[i+1:]...)
			bump(a.rev.threads)
			return
		}
	}
}

func (a *App) askLines(path string, side editor.DiffSide, start, end int) {
	label := fmt.Sprintf("%s:%d", path, start)
	if end > start {
		label += fmt.Sprintf("-%d", end)
	}
	a.newThread(thread{kind: threadLine, label: label, path: path, side: side, start: start, end: end})
}

func (a *App) askSection(title string) {
	a.newThread(thread{kind: threadSection, label: fmt.Sprintf(a.tx.SectionLabel, title), section: title})
}

func (a *App) askChange() {
	a.newThread(thread{kind: threadChange, label: a.tx.WholeChange})
}

// update runs fn on the main thread (at once without a window, in tests).
func (a *App) update(fn func()) {
	if a.win != nil {
		a.win.Update(fn)
	} else {
		fn()
	}
}

// send asks the thread's draft. The first question of a thread carries the
// context: what changed, where the guide is, and the lines or section asked
// about.
func (a *App) send(th *thread) {
	text := strings.TrimSpace(th.draft.Peek())
	if text == "" || th.busy.Peek() || a.page == nil || a.agents == nil {
		return
	}
	th.draft.Set("")
	th.addMessage(true, text)
	answer := th.addMessage(false, "")
	th.busy.Set(true)
	ctx, cancel := context.WithCancel(context.Background())
	th.cancel = cancel
	conv := th.conv
	l := a.page.loaded
	cmp, guidePath, hasGuide := l.Comparison, l.GuidePath, l.Guide != nil
	q := *th // what the context needs; fixed once the thread is made
	work := func() {
		defer cancel()
		var err error
		prompt := text
		if conv == nil {
			var ag asker
			if ag, err = a.agents.get(ctx); err == nil {
				conv, err = ag.NewSession(ctx)
			}
			if err == nil {
				c := conv
				a.update(func() { th.conv = c })
				prompt = a.threadContext(&q, cmp, guidePath, hasGuide) + "\n\n" + text
			}
		}
		if err == nil {
			err = conv.Prompt(ctx, prompt, func(e agent.Event) {
				a.update(func() {
					if e.Text != "" {
						answer.text.Update(func(t string) string { return t + e.Text })
					}
					if e.Tool != "" {
						answer.tools.Update(func(ts []string) []string { return append(ts, e.Tool) })
					}
					if e.Denied != "" {
						answer.denied.Update(func(ds []string) []string { return append(ds, e.Denied) })
					}
				})
			})
		}
		a.update(func() {
			th.cancel = nil
			th.busy.Set(false)
			if err != nil && ctx.Err() == nil {
				answer.err.Set(err.Error())
			}
			answer.done.Set(true)
		})
	}
	if a.win == nil {
		work()
		return
	}
	go work()
}

// languageNames name the readers' languages for the agent.
var languageNames = map[string]string{"en": "English", "ja": "Japanese"}

// threadContext tells the agent what the conversation is about.
func (a *App) threadContext(th *thread, cmp *repo.Comparison, guidePath string, hasGuide bool) string {
	var b strings.Builder
	lang := languageNames[a.lang]
	if lang == "" {
		lang = "English"
	}
	fmt.Fprintf(&b, "I am reviewing a code change in this repository with self-review. Answer my questions and review comments in %s. "+
		"Read whatever you need, but do not modify files or run commands that change anything.\n\n", lang)
	fmt.Fprintf(&b, "The change: %s. See it with `%s`.\n", cmp, gitCommand(cmp))
	if hasGuide {
		fmt.Fprintf(&b, "A guide that explains it is at %s.\n", guidePath)
	}
	switch th.kind {
	case threadChange:
		b.WriteString("\nMy question is about the change as a whole.")
	case threadSection:
		fmt.Fprintf(&b, "\nMy question is about the section %q of the guide.", th.section)
	case threadLine:
		fmt.Fprintf(&b, "\nMy question is about %s", th.label)
		if th.side == editor.DiffOld {
			b.WriteString(" (lines removed by the change, numbered as before it)")
		}
		b.WriteString(":\n\n```diff\n")
		b.WriteString(a.snippet(cmp, th))
		b.WriteString("```")
	}
	return b.String()
}

// gitCommand shows the change of a comparison.
func gitCommand(c *repo.Comparison) string {
	switch {
	case c.Mode == "commit":
		return "git show " + c.New
	case c.New == "":
		return "git diff " + c.Old
	}
	return "git diff " + c.Old + " " + c.New
}

// snippet is the asked lines with a little context, as a unified diff.
func (a *App) snippet(cmp *repo.Comparison, th *thread) string {
	fd, err := a.ws.Repo.Diff(cmp, th.path)
	if err != nil || fd.Binary {
		return "(not available)\n"
	}
	var b strings.Builder
	for _, g := range repo.Excerpt(fd.Lines, th.start, th.end, 2) {
		for _, i := range g {
			l := fd.Lines[i]
			sign := " "
			switch l.Type {
			case repo.Add:
				sign = "+"
			case repo.Del:
				sign = "-"
			}
			b.WriteString(sign + l.Text + "\n")
		}
	}
	return b.String()
}

// ---------- the Questions panel ----------

func (a *App) questionsPanel() {
	ui.Column().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.PaddingX(12), s.PaddingY(6), s.Gap(8), centered).Children(func() {
			ui.Text(a.agentTitle).Style(s.FontSize(12), bold)
			ui.Text(a.tx.ReadOnly).Style(s.FontSize(11), muted)
			ui.Spacer()
			ui.Button(a.tx.NewQuestion).OnClick(a.askChange)
		})
		ui.Divider()
		ui.ScrollView().Style(s.Grow(1), fillWidth).Children(func() {
			ui.Column().Style(s.Padding(12, 12, 160, 12), s.Gap(14), fillWidth).Children(func() {
				// The newest first.
				threads := func() []*thread {
					a.rev.threads.Get()
					ths := a.viewThreads()
					out := make([]*thread, 0, len(ths))
					for i := len(ths) - 1; i >= 0; i-- {
						out = append(out, ths[i])
					}
					return out
				}
				ui.Show(func() bool { return len(threads()) == 0 }, func() {
					ui.Text(a.tx.NoQuestions).Style(s.FontSize(13), muted)
				})
				ui.For(threads, func(th *thread) int { return th.id }, a.threadCard)
			})
		})
	})
}

func (a *App) threadCard(th *thread) {
	ui.Column().Style(s.Gap(8), s.Padding(12), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border), fillWidth).Children(func() {
		ui.Row().Style(s.Gap(8), centered).Children(func() {
			label := ui.Text(th.label).Style(s.FontSize(12), bold, s.Grow(1), oneLine)
			if th.kind == threadLine {
				label.Style(s.Underline(true), pointer).OnClick(func() { a.openFile(th.path, th.start, th.end) })
			}
			ui.Text("×").Style(s.FontSize(12), muted, pointer).Tooltip(a.tx.Delete).OnClick(func() { a.deleteThread(th) })
		})
		ui.For(func() []*message {
			th.msgsRev.Get()
			return th.msgs
		}, func(m *message) int { return m.id }, func(m *message) {
			if m.user {
				ui.Text(m.text).Style(s.FontSize(13), s.Padding(8), s.Radius(6), s.Background(s.Palette.Surface), fillWidth)
				return
			}
			a.answer(m)
		})
		send := func() { a.send(th) }
		input := ui.TextArea(th.draft).Placeholder(a.tx.AskPlaceholder).OnSubmit(send) // Cmd+Enter
		input.Style(fillWidth, s.Height(64))
		if th.focus {
			input.AutoFocus()
			th.focus = false
		}
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Spacer()
			ui.Show(th.busy, func() {
				ui.Button(a.tx.Stop).OnClick(func() {
					if th.cancel != nil {
						th.cancel()
					}
				})
			})
			ui.Button(a.tx.Send).Disabled(func() bool {
				return th.busy.Get() || strings.TrimSpace(th.draft.Get()) == ""
			}).OnClick(send)
		})
	})
}

// answer shows the agent's answer as it comes in: what it is doing until
// the first words, then the words.
func (a *App) answer(m *message) {
	small := s.Of(s.FontSize(12), fillWidth)
	ui.Show(func() bool { return !m.done.Get() && m.text.Get() == "" }, func() {
		ui.Text(func() string {
			if tools := m.tools.Get(); len(tools) > 0 {
				return tools[len(tools)-1]
			}
			return fmt.Sprintf(a.tx.Thinking, a.agentTitle)
		}).Style(small, muted)
	})
	ui.Show(func() bool { return m.text.Get() != "" }, func() {
		markdown.Stream(m.text, m.done, &a.md).Style(fillWidth)
	})
	ui.Show(func() bool { return len(m.denied.Get()) > 0 }, func() {
		ui.Text(func() string { return fmt.Sprintf(a.tx.Denied, strings.Join(m.denied.Get(), ", ")) }).Style(small, muted)
	})
	ui.Show(func() bool { return m.done.Get() && m.text.Get() == "" && m.err.Get() == "" }, func() {
		ui.Text(a.tx.NoAnswer).Style(small, muted)
	})
	ui.Show(func() bool { return m.err.Get() != "" }, func() {
		ui.Text(m.err).Style(small, danger)
	})
}
