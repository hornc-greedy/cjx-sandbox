// Package ui writes to the terminal and asks the user questions.
package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/x/term"
)

// ErrAborted is returned when the user leaves a prompt without answering it.
var ErrAborted = huh.ErrUserAborted

// Spin shows a spinner while fn runs and returns fn's error. Without a terminal
// it only runs fn.
func Spin(title string, fn func() error) error {
	if !Interactive() {
		return fn()
	}
	done, cleared := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(cleared)
		frames := []rune("|/-\\")
		for i := 0; ; i++ {
			select {
			case <-done:
				fmt.Fprint(os.Stderr, "\r\033[K")
				return
			case <-time.After(120 * time.Millisecond):
				fmt.Fprintf(os.Stderr, "\r%c %s", frames[i%len(frames)], title)
			}
		}
	}()
	err := fn()
	close(done)
	<-cleared
	return err
}

// Warnf reports a non-fatal problem on stderr.
func Warnf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format, args...)
}

// Confirm asks a yes/no question that defaults to no. Aborting returns ErrAborted.
func Confirm(title string) (bool, error) {
	return ConfirmNote(title, "")
}

// ConfirmNote is Confirm with a note rendered above the buttons.
func ConfirmNote(title, note string) (bool, error) {
	var ok bool
	err := runForm(huh.NewConfirm().Title(title).Description(note).
		Affirmative("Yes").Negative("No").Value(&ok))
	return ok, err
}

// An Option is one entry of a multi-select. The user reads Label and the
// caller gets back Value.
type Option struct {
	Label string
	Value string
}

// PickMany returns the values of the options the user ticked. Nothing is
// preselected.
func PickMany(title, body string, options []Option) ([]string, error) {
	opts := make([]huh.Option[string], 0, len(options))
	for _, o := range options {
		opts = append(opts, huh.NewOption(o.Label, o.Value))
	}
	var picked []string
	err := runFormWith(menuKeys(), huh.NewMultiSelect[string]().
		Title(title).Description(body).Options(opts...).Value(&picked))
	return picked, err
}

// PickAtOrEnd shows labels as a list of actions with the cursor on at. It
// returns the index under the cursor and true when Space picked it to act on.
// It returns false when Enter ended the list.
func PickAtOrEnd(title, body string, labels []string, at int) (int, bool, error) {
	if !Interactive() {
		return 0, false, errNoTerminal
	}
	opts := make([]huh.Option[int], 0, len(labels))
	for i, l := range labels {
		opts = append(opts, huh.NewOption(l, i))
	}
	idx := at
	form := huh.NewForm(huh.NewGroup(huh.NewSelect[int]().
		Title(title).Description(body).Options(opts...).Value(&idx))).
		WithKeyMap(listKeys())
	q := &quietForm{form: form}
	if _, err := tea.NewProgram(q).Run(); err != nil {
		return 0, false, err
	}
	if form.State == huh.StateAborted {
		return 0, false, ErrAborted
	}
	return idx, q.act, nil
}

// answeredWithSpace reports whether msg is Space rather than Enter. ok is false
// for any other message.
func answeredWithSpace(msg tea.Msg) (space, ok bool) {
	k, isKey := msg.(tea.KeyMsg)
	if !isKey {
		return false, false
	}
	switch k.String() {
	case " ":
		return true, true
	case "enter":
		return false, true
	}
	return false, false
}

// Pick shows the labels as a menu and returns the index of the chosen one.
// Aborting the menu returns huh.ErrUserAborted.
func Pick(title string, labels []string) (int, error) {
	opts := make([]huh.Option[int], 0, len(labels))
	for i, l := range labels {
		opts = append(opts, huh.NewOption(l, i))
	}
	var idx int
	err := runFormWith(menuKeys(),
		huh.NewSelect[int]().Title(title).Options(opts...).Value(&idx))
	return idx, err
}

// Ask reads one line. validate may be nil. It runs on every keystroke and its
// error shows under the field.
func Ask(title, placeholder string, validate func(string) error) (string, error) {
	var value string
	input := huh.NewInput().Title(title).Placeholder(placeholder).Value(&value)
	if validate != nil {
		input = input.Validate(validate)
	}
	err := runFormWith(askKeys(), input)
	return value, err
}

// AskSecret is Ask with the input shown as dots.
func AskSecret(title, description string, validate func(string) error) (string, error) {
	var value string
	input := huh.NewInput().Title(title).Description(description).
		EchoMode(huh.EchoModePassword).Value(&value).Validate(validate)
	err := runFormWith(askKeys(), input)
	return value, err
}

// NonEmpty builds a validator for Ask that names what is missing.
func NonEmpty(what string) func(string) error {
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return errors.New("enter " + what)
		}
		return nil
	}
}

// PickDir browses directories from start down. Files cannot be chosen.
func PickDir(title, start string) (string, error) {
	var dir string
	err := runFormWith(pickerKeys(), huh.NewFilePicker().
		Title(title).
		Description("Enter takes it, backspace goes up. Esc finishes, or goes back\n"+
			"if you picked nothing.").
		CurrentDirectory(start).
		DirAllowed(true).FileAllowed(false).
		ShowSize(false).ShowPermissions(false).
		Picking(true).Height(10).Value(&dir))
	return dir, err
}

// pickerKeys relabels the file picker keys. huh puts Enter on both Open and
// Submit. With directories selectable, Enter selects and only the arrow opens.
func pickerKeys() *huh.KeyMap {
	km := huh.NewDefaultKeyMap()
	km.FilePicker.Open = key.NewBinding(key.WithKeys("l", "right", "enter"),
		key.WithHelp("→", "open"))
	km.FilePicker.Submit = key.NewBinding(key.WithKeys("enter"),
		key.WithHelp("enter", "select"))
	km.FilePicker.Close = key.NewBinding(key.WithKeys("esc"),
		key.WithHelp("esc", "stop"))
	return km
}

// AskDir reads a path with Tab completion. An empty answer means no more
// directories.
func AskDir(title string) (string, error) {
	var path string
	in := huh.NewInput().Title(title).
		Description("Tab completes; empty and Enter finishes, or goes back if you typed nothing.").
		Value(&path).Validate(existingDir)
	err := runFormWith(dirKeys(),
		in.SuggestionsFunc(func() []string { return dirsCompleting(path) }, &path))
	return path, err
}

// dirKeys is askKeys with completion on Tab. Tab is free because a one-field
// form has no next field.
func dirKeys() *huh.KeyMap {
	km := askKeys()
	km.Input.AcceptSuggestion = key.NewBinding(
		key.WithKeys("tab", "ctrl+e"), key.WithHelp("tab", "complete"))
	return km
}

func existingDir(path string) error {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return nil
}

func dirsCompleting(typed string) []string {
	dir, frag := filepath.Split(typed)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), frag) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// Note shows body until the user dismisses it.
func Note(title, body string) error {
	return runForm(huh.NewNote().Title(title).Description(body).Next(true).NextLabel("Back"))
}

// IgnoreUserAbort returns nil for ErrAborted and err otherwise.
func IgnoreUserAbort(err error) error {
	if errors.Is(err, ErrAborted) {
		return nil
	}
	return err
}

// Interactive reports whether stdin and stdout are both a terminal, which a
// huh form needs.
func Interactive() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

// askKeys makes Esc leave a text prompt, since the arrows move the cursor. A
// one-field input renders help only for submit, so that entry names both keys.
func askKeys() *huh.KeyMap {
	km := huh.NewDefaultKeyMap()
	km.Quit = key.NewBinding(key.WithKeys("esc", "ctrl+c"))
	km.Input.Submit = key.NewBinding(key.WithKeys("enter"),
		key.WithHelp("enter", "submit • esc back"))
	return km
}

// menuKeys makes the left arrow leave a list prompt. A one-field form renders
// help only for the filter binding, so that entry names both keys.
func menuKeys() *huh.KeyMap {
	km := huh.NewDefaultKeyMap()
	km.Quit = key.NewBinding(key.WithKeys("left", "ctrl+c"))
	back := key.NewBinding(key.WithKeys("left", "/"),
		key.WithHelp("←", "back • / filter"))
	km.Select.Filter = back
	km.MultiSelect.Filter = back
	return km
}

// listKeys is menuKeys for a list of actions. Space submits like Enter, so the
// filter is off.
func listKeys() *huh.KeyMap {
	km := menuKeys()
	km.Select.Filter = key.NewBinding(key.WithKeys("left"), key.WithHelp("←", "back"))
	km.Select.Submit = key.NewBinding(key.WithKeys("enter", " "),
		key.WithHelp("enter", "submit"))
	return km
}

func runForm(fields ...huh.Field) error {
	return runFormWith(huh.NewDefaultKeyMap(), fields...)
}

var errNoTerminal = errors.New(
	"this prompt needs an interactive shell: stdin and stdout must be a terminal")

func runFormWith(km *huh.KeyMap, fields ...huh.Field) error {
	if !Interactive() {
		return errNoTerminal
	}
	return runQuietly(huh.NewForm(huh.NewGroup(fields...)).WithKeyMap(km))
}

// runQuietly runs a form and clears it afterwards, so prompts in a row do not
// stack on the screen.
func runQuietly(form *huh.Form) error {
	if _, err := tea.NewProgram(&quietForm{form: form}).Run(); err != nil {
		return err
	}
	if form.State == huh.StateAborted {
		return huh.ErrUserAborted
	}
	return nil
}

// quietForm renders nothing once the form is done. bubbletea draws the view
// once more on exit, and an empty view clears the prompt. act records whether
// Space rather than Enter finished the form.
type quietForm struct {
	form *huh.Form
	act  bool
}

func (q *quietForm) Init() tea.Cmd { return q.form.Init() }

func (q *quietForm) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if act, ok := answeredWithSpace(msg); ok {
		q.act = act
	}
	form, cmd := q.form.Update(msg)
	q.form, _ = form.(*huh.Form)
	if q.form.State != huh.StateNormal {
		return q, tea.Quit
	}
	return q, cmd
}

func (q *quietForm) View() string {
	if q.form.State != huh.StateNormal {
		return ""
	}
	return q.form.View()
}
