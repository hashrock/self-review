// Package app shows a review in a native MyGo window: no server, no web page.
// The window's lifetime is the process's: closing it ends the review.
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/ja" // MyGo's own menus and controls in Japanese
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/hashrock/self-review/internal/agent"
	"github.com/hashrock/self-review/internal/config"
	"github.com/hashrock/self-review/internal/guide"
	"github.com/hashrock/self-review/internal/install"
	"github.com/hashrock/self-review/internal/repo"
	"github.com/hashrock/self-review/internal/review"
)

// App is the state the window shows. Its methods other than load run on the
// main thread, in the view or its event handlers.
//
// The view is made once and follows signals. The state stays in plain
// fields; each part of the window that shows some of it follows one of
// the revisions in rev, which the methods changing that state bump.
type App struct {
	rev  revisions
	ws   *review.Workspace
	win  *mygo.Window
	lang string
	tx   *text

	view  string // review.View*
	whole review.Entry
	list  []review.Entry // commit mode entries
	base  string

	page     *page // the loaded view; nil until the first load
	loading  bool
	loadSeq  int
	errorMsg string

	split       *ui.Signal[float32] // left pane's percentage
	mode        *ui.Signal[bool]    // the commit-mode switch: on while a commit's view shows
	changesOpen bool
	tabs        []*tab
	active      int // index into tabs, -1 when none

	md markdown.Options

	// The agent questions go to, started at the first one, and the
	// conversations with it (of every view; each shows in its own).
	agents        *agentHolder
	agentTitle    string
	threads       []*thread
	threadSeq     int
	questionsOpen bool       // the right pane shows Questions rather than a file
	rightOpen     bool       // the right pane shows at all; closed for reading
	menuAt        menuTarget // what the pointer is over in the guide
	menuOpen      menuTarget // what the open menu is about

	// cli is whether the command-line tool needs installing, for the
	// welcome screen: checked in the background, as it asks the login shell.
	cli cliState

	// recent lists recently opened repositories, for the welcome screen.
	recent []config.Recent

	// openDir opens a folder chosen or dropped in the window.
	openDir func(dir string)

	// pendingFile is opened on the right once the next load is done.
	pendingFile              string
	pendingStart, pendingEnd int
}

// revisions are what the parts of the window follow: each counts the
// changes to some of the App's state.
type revisions struct {
	page    *ui.Signal[int] // the workspace, view, loaded page, loading and error
	pane    *ui.Signal[int] // the right pane: open, its tabs, Changes and Questions
	threads *ui.Signal[int] // the conversations: added or deleted
	welcome *ui.Signal[int] // the welcome screen: recent repositories, the command-line tool
}

func newRevisions() revisions {
	return revisions{page: ui.NewSignal(0), pane: ui.NewSignal(0), threads: ui.NewSignal(0), welcome: ui.NewSignal(0)}
}

// bump tells what follows r that its state changed.
func bump(r *ui.Signal[int]) { r.Update(func(n int) int { return n + 1 }) }

// page is a loaded view, with the diff states its widgets keep.
type page struct {
	loaded *review.Loaded
	title  string
	blocks []block
	added  int
	del    int
	// viewed is whether each file (by path) is viewed, for the check boxes
	// and counts that show it; made on the main thread, in init.
	viewed map[string]*ui.Signal[bool]
}

// init makes the page's signals: on the main thread, as the page is shown.
func (p *page) init() {
	p.viewed = map[string]*ui.Signal[bool]{}
	for _, f := range p.loaded.Files {
		p.viewed[f.Path] = ui.NewSignal(f.Viewed)
	}
	for i := range p.blocks {
		p.blocks[i].open = ui.NewSignal(true)
	}
}

// readingTheme is the light theme without its blue: the window is for
// reading, so controls and selections stay in quiet grays.
var readingTheme = func() *ui.Theme {
	th := ui.LightTheme()
	th.Accent = s.Hex("#52525b")
	th.AccentHover = s.Hex("#3f3f46")
	th.AccentPressed = s.Hex("#27272a")
	th.Selection = s.RGBA(113, 113, 122, 0.20)
	th.Focus = s.RGBA(113, 113, 122, 0.50)
	return th
}()

// readingMarkdown sets the guide's prose larger and looser than the
// defaults, for reading. Its code blocks keep GitHub's colors.
var readingMarkdown = func() *markdown.Theme {
	th := markdown.DefaultTheme(readingTheme)
	th.FontSize = 16
	th.LineHeight = 1.8
	th.BlockSpacing = 1.0
	return th
}()

// codeTheme colors the diffs: GitHub's code colors.
var codeTheme = editor.DefaultTheme(readingTheme)

// excerptPart is one group of an excerpt's lines, shown as a diff without
// numbers or signs: the colors tell additions from deletions.
type excerptPart struct {
	rows []codeRow
}

// span is the file lines the part shows, new side first.
func (p *excerptPart) span() (editor.DiffSide, int, int) {
	start, end, side := 0, 0, editor.DiffNew
	for _, r := range p.rows {
		if r.new > 0 {
			if start == 0 {
				start = r.new
			}
			end = r.new
		}
	}
	if start == 0 {
		side = editor.DiffOld
		for _, r := range p.rows {
			if start == 0 {
				start = r.old
			}
			end = r.old
		}
	}
	return side, start, end
}

// kindMessage is a commit message body, shown as plain text.
const kindMessage guide.BlockKind = "message"

type block struct {
	kind    guide.BlockKind
	src     string // markdown, or the excerpt's introduction
	path    string
	label   string
	start   int
	end     int
	status  string
	parts   []*excerptPart // an excerpt's groups of lines, each its own diff
	section string         // markdown: the ## section this block starts, if any
	err     string
	open    *ui.Signal[bool] // excerpt shown (not folded)
}

type tab struct {
	path       string
	start, end int
	rows       []codeRow // the whole file, with its changes
	hover      int       // the row under the pointer, -1 for none
	menuRow    int       // the row the open menu is about
	err        string
	scrollTo   int     // line (from 1) to bring into view as the file shows, 0 for none
	rowWidth   float32 // the widest row's width, 0 until measured
}

// New creates the app for a workspace, showing its texts in lang.
func New(ws *review.Workspace, initialView, lang string) *App {
	if initialView == "" {
		initialView = review.ViewBranch
	}
	a := &App{lang: lang, tx: textFor(lang), changesOpen: true, active: -1}
	a.rev = newRevisions()
	a.split = ui.NewSignal[float32](55)
	a.mode = ui.NewSignal(false)
	a.md.Theme = readingMarkdown
	// One selection across the guide, whose right-click menu is ours (with
	// Copy), rather than each block's own.
	a.md.ShareSelection = true
	a.setWorkspace(ws, initialView)
	if ws == nil {
		a.recent = config.RecentRepos()
	}
	return a
}

type cliState struct {
	checked, needed bool
	message         string // after installing: where, or what went wrong
	failed          bool
}

// checkCLI finds out whether to offer installing the command, when running
// from the app bundle.
func (a *App) checkCLI() {
	if _, inApp := install.Binary(); !inApp {
		return
	}
	go func() {
		st := install.Check()
		a.update(func() {
			a.cli.checked, a.cli.needed = true, !st.Ours
			bump(a.rev.welcome)
		})
	}()
}

func (a *App) installCLI() {
	res, err := install.Install()
	switch {
	case err != nil:
		a.cli.message, a.cli.failed = err.Error(), true
	case res.Shadowed != "":
		a.cli.message, a.cli.failed = fmt.Sprintf(a.tx.CLIShadowed, res.Link, res.Shadowed), true
	default:
		a.cli.message, a.cli.failed, a.cli.needed = fmt.Sprintf(a.tx.CLIInstalled, res.Link), false, false
	}
	bump(a.rev.welcome)
}

// setWorkspace points the app at a workspace (nil for the welcome screen).
func (a *App) setWorkspace(ws *review.Workspace, view string) {
	if view == "" {
		view = review.ViewBranch
	}
	a.ws, a.view = ws, view
	a.page, a.tabs, a.active, a.errorMsg = nil, nil, -1, ""
	if ws != nil {
		a.changesOpen = !ws.State.ChangesClosed()
	}
	a.mode.Set(a.commitMode())
	bump(a.rev.page)
	bump(a.rev.pane)
}

func anyOpen(apps []*App) bool {
	for _, a := range apps {
		if a.win != nil && !a.win.IsDestroyed() {
			return true
		}
	}
	return false
}

// Opener turns a command line (of this launch, or of a later one forwarded
// to this process) into what to show. "open --repo <dir>" must work too: the
// window uses it for folders chosen or dropped in it.
type Opener func(args []string, workingDir string) (*Request, error)

// Request is what to show: a workspace (nil for the welcome screen, as when
// the app is opened from Finder), the view to start at, the reader's
// language, and optionally a file to open on the right with a line range.
type Request struct {
	Workspace  *review.Workspace
	View, Lang string
	File       string
	Start, End int
	Agent      agent.Spec // the coding agent questions go to
}

// launcher keeps the process's windows: one per guide directory, plus at
// most one welcome window.
type launcher struct {
	open Opener
	apps []*App
}

// Main runs the app: one process for every review window. A later launch
// hands its command line to the running process, which reloads and focuses
// the window of the same guides, or opens a window for others, and exits.
// It returns when the last window is closed.
func Main(args []string, open Opener) error {
	if !mygo.App.RequestSingleInstanceLock() {
		return nil // the running instance took the command line
	}
	l := &launcher{open: open}
	mygo.App.SetLanguages("en", "ja")
	mygo.App.OnSecondInstance(l.launch)
	mygo.App.OnQuit(func() {
		for _, a := range l.apps {
			if a.agents != nil {
				a.agents.close()
			}
		}
	})
	wd, _ := os.Getwd()
	mygo.App.WhenReady(func() {
		// Opened from Finder: offer to move into Applications first.
		if args == nil && offerMove() {
			return
		}
		l.launch(args, wd)
	})
	return mygo.App.Run()
}

// launch shows what a command line asks for.
func (l *launcher) launch(args []string, wd string) {
	req, err := l.open(args, wd)
	if err != nil {
		mygo.Dialog.Error("self-review", err.Error())
		if !anyOpen(l.apps) {
			mygo.App.Quit()
		}
		return
	}
	l.show(req, nil)
}

// show shows req in the window of the same guides if one is open, else in
// into (a welcome window to turn into a review), else in a new window.
func (l *launcher) show(req *Request, into *App) {
	mygo.App.SetLocale(req.Lang) // MyGo's own controls and menus follow
	if req.Workspace != nil {
		_ = config.AddRecent(req.Workspace.Repo.Root) // a convenience: losing it is harmless
	}
	if req.Workspace == nil {
		for _, a := range l.apps {
			if a.ws == nil && a.win != nil && !a.win.IsDestroyed() {
				a.win.Show()
				a.win.Focus()
				return
			}
		}
		l.newWindow(New(nil, "", req.Lang))
		return
	}
	for _, a := range l.apps {
		if a.ws != nil && a.ws.Dir == req.Workspace.Dir && a.win != nil && !a.win.IsDestroyed() {
			a.pendingFile, a.pendingStart, a.pendingEnd = req.File, req.Start, req.End
			if req.View != "" && req.View != a.view {
				a.selectView(req.View)
			} else {
				a.reload()
			}
			a.win.Show()
			a.win.Focus()
			return
		}
	}
	if into != nil && into.ws == nil {
		into.setWorkspace(req.Workspace, req.View)
		into.setAgent(req.Agent)
		into.pendingFile, into.pendingStart, into.pendingEnd = req.File, req.Start, req.End
		into.win.SetTitle(into.title())
		into.reload()
		return
	}
	a := New(req.Workspace, req.View, req.Lang)
	a.setAgent(req.Agent)
	a.pendingFile, a.pendingStart, a.pendingEnd = req.File, req.Start, req.End
	l.newWindow(a)
}

func (l *launcher) newWindow(a *App) {
	a.openDir = func(dir string) { l.openDir(dir, a) }
	a.open()
	if a.ws == nil {
		a.checkCLI()
	}
	l.apps = append(l.apps, a)
}

// openDir opens a folder chosen or dropped in a's window. A file stands for
// the folder it is in.
func (l *launcher) openDir(dir string, a *App) {
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		dir = filepath.Dir(dir)
	}
	req, err := l.open([]string{"open", "--repo", dir}, "")
	if err != nil {
		a.setError(err.Error())
		return
	}
	a.setError("")
	l.show(req, a)
}

// setError shows msg, or no error when "", on the welcome screen or over
// the guide.
func (a *App) setError(msg string) {
	a.errorMsg = msg
	bump(a.rev.page)
	bump(a.rev.welcome)
}

// offerMove asks to move the app into Applications when it runs from
// elsewhere, as from Downloads. It reports whether the app is moving (and
// relaunching from there), when nothing else should be shown.
func offerMove() bool {
	bundle, ok := install.OutsideApplications()
	if !ok {
		return false
	}
	cfg, _ := config.Load()
	if cfg.NoMovePrompt {
		return false
	}
	tx := textFor(cfg.ResolvedLang())
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Title:         "self-review",
		Message:       tx.MoveTitle,
		Detail:        tx.MoveDetail,
		Buttons:       []string{tx.MoveButton, tx.NotNow},
		DefaultButton: 0,
		CancelButton:  1,
		CheckboxLabel: tx.DontAskAgain,
	})
	if err != nil {
		return false
	}
	if res.CheckboxChecked {
		cfg.NoMovePrompt = true
		_ = config.Save(cfg)
	}
	if res.Button != 0 {
		return false
	}
	dest, err := install.MoveToApplications(bundle)
	if err != nil {
		mygo.Dialog.Error("self-review", err.Error())
		return false
	}
	if err := install.Relaunch(dest); err != nil {
		mygo.Dialog.Error("self-review", err.Error())
		return false
	}
	mygo.App.Quit()
	return true
}

// chooseFolder asks for a folder; "" when none is chosen.
func (a *App) chooseFolder() string {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      a.win,
		Title:       "self-review",
		Message:     a.tx.ChooseRepo,
		ButtonLabel: a.tx.Review,
		Directory:   true,
	})
	if err != nil || len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// open creates the window; call on the main thread.
func (a *App) open() {
	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title:   a.title(),
		Width:   1440,
		Height:  900,
		Content: ui.View(a.View),
	})
	a.win.Focus()
	a.win.OnClosed(func() {
		if a.agents != nil {
			a.agents.close() // the agent ends with its window
		}
	})
	if a.ws != nil {
		a.reload()
	}
}

func (a *App) title() string {
	if a.ws == nil {
		return "self-review"
	}
	return "self-review — " + a.ws.Repo.Name()
}

// Reload reads the views and the current view again, as after the guide changed.
func (a *App) Reload() {
	if a.win != nil {
		a.win.Update(a.reload)
	}
}

// reload loads off the main thread and swaps the result in on it.
func (a *App) reload() {
	if a.ws == nil {
		return
	}
	a.loadSeq++
	seq, view := a.loadSeq, a.view
	a.loading = true
	bump(a.rev.page)
	work := func() {
		whole, list, base, verr := a.ws.Views()
		p, err := a.buildPage(view)
		done := func() {
			if seq != a.loadSeq {
				return
			}
			a.loading = false
			a.whole, a.list, a.base = whole, list, base
			defer bump(a.rev.page)
			if err != nil {
				a.errorMsg = err.Error()
				return
			}
			a.errorMsg = ""
			if verr != nil {
				a.errorMsg = verr.Error()
			}
			p.init()
			a.page = p
			a.reopenTabs()
			if a.pendingFile != "" {
				a.openFile(a.pendingFile, a.pendingStart, a.pendingEnd)
				a.pendingFile = ""
			}
		}
		if a.win != nil {
			a.win.Update(done)
		} else {
			done()
		}
	}
	if a.win == nil {
		work() // no window (tests): load in place
		return
	}
	go work()
}

// buildPage loads a view and prepares a diff state for every excerpt.
func (a *App) buildPage(view string) (*page, error) {
	l, err := a.ws.Load(view)
	if err != nil {
		return nil, err
	}
	p := &page{loaded: l, title: l.Title(a.ws)}
	if p.title == "" {
		p.title = a.tx.WholeTitle
		if view == review.ViewWorktree {
			p.title = a.tx.WorktreeTitle
		}
	}
	for _, f := range l.Files {
		p.added += f.Added
		p.del += f.Deleted
	}
	diffs := map[string]*repo.FileDiff{}
	diffOf := func(path string) (*repo.FileDiff, error) {
		if d, ok := diffs[path]; ok {
			return d, nil
		}
		d, err := a.ws.Repo.Diff(l.Comparison, path)
		if err == nil {
			diffs[path] = d
		}
		return d, err
	}
	excerpt := func(b guide.Block) block {
		bl := block{kind: guide.KindExcerpt, src: b.Markdown, path: b.Path, start: b.StartLine, end: b.EndLine}
		fd, err := diffOf(b.Path)
		switch {
		case err != nil:
			bl.err = err.Error()
		case fd.Status == "missing":
			bl.err = a.tx.FileNotFound
		case fd.Binary:
			bl.err = a.tx.Binary
		default:
			bl.status = fd.Status
			groups := repo.Excerpt(fd.Lines, b.StartLine, b.EndLine, repo.ExcerptContext)
			if groups == nil {
				bl.err = a.tx.NoLinesInRange
				break
			}
			bl.parts = excerptParts(b.Path, fd.Lines, groups)
		}
		return bl
	}

	if l.Guide == nil {
		if l.Message != "" {
			p.blocks = append(p.blocks, block{kind: kindMessage, src: l.Message})
		}
		for _, f := range l.Files {
			p.blocks = append(p.blocks, excerpt(guide.Block{Kind: guide.KindExcerpt, Path: f.Path}))
		}
		return p, nil
	}
	for _, b := range l.Guide.Blocks {
		switch b.Kind {
		case guide.KindMarkdown:
			p.blocks = append(p.blocks, splitSections(b.Markdown)...)
		case guide.KindExcerpt:
			p.blocks = append(p.blocks, excerpt(b))
		case guide.KindRelated:
			p.blocks = append(p.blocks, block{kind: b.Kind, path: b.Path, label: b.Label, start: b.StartLine, end: b.EndLine})
		}
	}
	return p, nil
}

// splitSections cuts markdown at its ## headings, so each section's first
// block knows the section it starts.
func splitSections(src string) []block {
	var out []block
	var cur []string
	title := ""
	flush := func() {
		if text := strings.Trim(strings.Join(cur, "\n"), "\n"); text != "" || title != "" {
			out = append(out, block{kind: guide.KindMarkdown, src: text, section: title})
		}
		cur, title = nil, ""
	}
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			title = strings.TrimSpace(line[3:])
		}
		cur = append(cur, line)
	}
	flush()
	return out
}

// excerptParts turns each group of chosen lines into rows to draw.
func excerptParts(path string, lines []repo.Line, groups [][]int) []*excerptPart {
	var parts []*excerptPart
	for _, g := range groups {
		parts = append(parts, &excerptPart{rows: codeRows(path, lines, g)})
	}
	return parts
}

// ---------- tabs and files ----------

func (a *App) openFile(path string, start, end int) {
	defer bump(a.rev.pane)
	a.questionsOpen, a.rightOpen = false, true
	if end == 0 {
		end = start
	}
	for i, t := range a.tabs {
		if t.path == path {
			a.active = i
			if start > 0 {
				t.start, t.end, t.scrollTo = start, end, start
			}
			return
		}
	}
	t := &tab{path: path, start: start, end: end, scrollTo: start}
	a.loadTab(t)
	a.tabs = append(a.tabs, t)
	a.active = len(a.tabs) - 1
}

func (a *App) loadTab(t *tab) {
	t.err, t.rows, t.hover, t.rowWidth = "", nil, -1, 0
	if a.page == nil {
		return
	}
	fd, err := a.ws.Repo.Diff(a.page.loaded.Comparison, t.path)
	switch {
	case err != nil:
		t.err = err.Error()
		return
	case fd.Status == "missing":
		t.err = a.tx.NotInComparison
		return
	case fd.Binary:
		t.err = a.tx.Binary
		return
	}
	idx := make([]int, len(fd.Lines))
	for i := range idx {
		idx[i] = i
	}
	t.rows = codeRows(t.path, fd.Lines, idx)
}

// reopenTabs reloads open tabs against the newly loaded view.
func (a *App) reopenTabs() {
	for _, t := range a.tabs {
		a.loadTab(t)
	}
	bump(a.rev.pane)
}

func (a *App) closeTab(i int) {
	a.tabs = append(a.tabs[:i], a.tabs[i+1:]...)
	if a.active >= len(a.tabs) {
		a.active = len(a.tabs) - 1
	}
	bump(a.rev.pane)
}

// chooseTab shows the open file at i.
func (a *App) chooseTab(i int) {
	a.active, a.questionsOpen = i, false
	bump(a.rev.pane)
}

// toggleRight opens or closes the right pane.
func (a *App) toggleRight() {
	a.rightOpen = !a.rightOpen
	bump(a.rev.pane)
}

func (a *App) selectView(view string) {
	if view == a.view {
		return
	}
	a.view = view
	a.mode.Set(a.commitMode())
	a.tabs, a.active = nil, -1
	a.page = nil
	bump(a.rev.page)
	bump(a.rev.pane)
	bump(a.rev.threads)
	a.reload()
}

func (a *App) setViewed(f *review.File, viewed bool) {
	sig := a.page.viewed[f.Path]
	if err := a.ws.State.Set(f.Key, viewed); err != nil {
		if sig != nil {
			sig.Set(f.Viewed) // as it was
		}
		a.setError(a.tx.CannotSaveViewed + err.Error())
		return
	}
	f.Viewed = viewed
	if sig != nil {
		sig.Set(viewed)
	}
	n := 0
	for _, g := range a.page.loaded.Files {
		if g.Viewed {
			n++
		}
	}
	for i := range a.list {
		if a.list[i].View == a.view {
			a.list[i].ViewedFiles = n
		}
	}
}

func (a *App) file(path string) *review.File {
	if a.page == nil {
		return nil
	}
	for i := range a.page.loaded.Files {
		if a.page.loaded.Files[i].Path == path {
			return &a.page.loaded.Files[i]
		}
	}
	return nil
}

func (a *App) toggleChanges() {
	defer bump(a.rev.pane)
	a.changesOpen = !a.changesOpen
	_ = a.ws.State.SetChangesClosed(!a.changesOpen) // a preference: losing it is harmless
}

func (a *App) commitMode() bool { return a.view != review.ViewBranch }

func (a *App) step(d int) {
	for i, e := range a.list {
		if e.View == a.view && i+d >= 0 && i+d < len(a.list) {
			a.selectView(a.list[i+d].View)
			return
		}
	}
}
