package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/flanksource/clicky/rpc"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/flanksource/telltale/internal/terminalui"
)

var (
	questionAccent = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	questionGood   = lipgloss.NewStyle().Foreground(lipgloss.Color("78"))
	questionBox    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("244")).Padding(0, 2)
)

// narrowestForm is how many columns a form needs. Its fields panic with a few.
const narrowestForm = 40

var errStopped = errors.New("stopped, and nothing was made")

// questions are asked of a person in a terminal.
type questions struct {
	in  io.Reader
	out io.Writer
	// plain asks line by line, for screen readers.
	plain bool
	// width of the terminal, or 0 where it does not matter.
	width int
	// asked is whether there was a question whose answer a flag or argument has.
	asked bool
}

// questionsFor is nil where there is nobody to ask: without a terminal, and for a
// request to the server. Standard output can be a file.
func questionsFor(cmd *cobra.Command) *questions {
	if cmd.Context() == nil {
		// The server describes commands that do not run.
		return nil
	}
	_, remote := rpc.RequestFromContext(cmd.Context())
	in, isFile := cmd.InOrStdin().(*os.File)
	out, isShown := cmd.ErrOrStderr().(*os.File)
	if remote || !isFile || !isShown || !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return nil
	}
	// Without a size the terminal is taken as too narrow for a form.
	width, _, _ := term.GetSize(int(out.Fd()))
	return &questions{in: in, out: out, width: width, plain: os.Getenv("ACCESSIBLE") != "" || width < narrowestForm}
}

// asking has a command ask in a terminal for what it was not given. missing gives
// the arguments, and sets flags. Cobra checks the required ones after that.
func asking(cmd *cobra.Command, missing func(q *questions, cmd *cobra.Command, args []string) ([]string, error)) *cobra.Command {
	check, run := cmd.Args, cmd.RunE
	var q *questions
	var answered []string
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		err := check(cmd, args)
		if err != nil && len(args) == 0 && questionsFor(cmd) != nil {
			return nil
		}
		return err
	}
	cmd.PreRunE = func(cmd *cobra.Command, args []string) (err error) {
		// Only a terminal's process has one, so requests to the server share nothing.
		if asker := questionsFor(cmd); asker != nil {
			q = asker
			answered, err = missing(q, cmd, args)
		}
		return err
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if q == nil {
			return run(cmd, args)
		}
		if err := run(cmd, answered); err != nil {
			return err
		}
		if q.asked {
			q.say("", terminalui.Muted.Render("The same without questions:"), commandLine(cmd, answered))
		}
		return nil
	}
	return cmd
}

// commandLine is a command with the flags that were set.
func commandLine(cmd *cobra.Command, args []string) string {
	words := []string{cmd.CommandPath()}
	for _, arg := range args {
		words = append(words, shellWord(arg))
	}
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		value := flag.Value.String()
		switch list, isList := flag.Value.(pflag.SliceValue); {
		case isList:
			value = strings.Join(list.GetSlice(), ",")
		case flag.Value.Type() == "stringToString":
			pairs := strings.Split(strings.Trim(value, "[]"), ",")
			slices.Sort(pairs)
			value = strings.Join(pairs, ",")
		case flag.Value.Type() == "bool" && value == "true":
			words = append(words, "--"+flag.Name)
			return
		case flag.Value.Type() == "bool":
			words = append(words, "--"+flag.Name+"="+value)
			return
		}
		words = append(words, "--"+flag.Name, shellWord(value))
	})
	return strings.Join(words, " ")
}

func shellWord(text string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./-_", r)
	}
	if text != "" && strings.IndexFunc(text, func(r rune) bool { return !plain(r) }) < 0 {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func (q *questions) ask(ctx context.Context, fields ...huh.Field) error {
	form := huh.NewForm(huh.NewGroup(fields...)).WithInput(q.in).WithOutput(q.out).WithTheme(huh.ThemeFunc(questionTheme)).WithAccessible(q.plain)
	if q.plain {
		return errors.Join(form.RunWithContext(ctx), ctx.Err())
	}
	form.SubmitCmd, form.CancelCmd = tea.Quit, tea.Interrupt
	shown := &shownForm{form: form}
	_, err := tea.NewProgram(shown, tea.WithContext(ctx), tea.WithInput(q.in), tea.WithOutput(q.out)).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return errStopped
	}
	return errors.Join(err, shown.erase(q.out))
}

// keeping lets an empty line keep an answer that is there, where questions are
// plain. In a form the answer is in the field.
func (q *questions) keeping(current string, check func(string) error) func(string) error {
	return func(text string) error {
		if q.plain && text == "" && current != "" {
			return nil
		}
		return check(strings.TrimSpace(text))
	}
}

// text is a question with a line as its answer.
type text struct {
	title, about, example string
	// answer has a suggestion, and gets the answer.
	answer *string
	// check is nil where the answer can be empty or anything.
	check func(string) error
	// path has ~ stand for the home directory, as in a shell.
	path bool
}

func (t text) read(answer string) string {
	answer = strings.TrimSpace(answer)
	inside, home := strings.CutPrefix(answer, "~/")
	if !t.path || !home {
		return answer
	}
	// Without a home, the check says that there is no such path.
	if directory, err := os.UserHomeDir(); err == nil {
		return filepath.Join(directory, inside)
	}
	return answer
}

// texts asks several at once.
func (q *questions) texts(ctx context.Context, list ...text) error {
	var fields []huh.Field
	for i := range list {
		one := &list[i]
		if one.check == nil {
			one.check = func(string) error { return nil }
		}
		title := one.title
		if q.plain && *one.answer != "" {
			title += " [" + *one.answer + "]"
		}
		fields = append(fields, huh.NewInput().Title(title).Description(one.about).Placeholder(one.example).Value(one.answer).Validate(q.keeping(*one.answer, func(answer string) error { return one.check(one.read(answer)) })))
	}
	if err := q.ask(ctx, fields...); err != nil {
		return err
	}
	for _, one := range list {
		*one.answer = one.read(*one.answer)
		// Plain questions end without an answer where the input does.
		if err := one.check(*one.answer); err != nil {
			return fmt.Errorf("%s: %w", one.title, err)
		}
	}
	return nil
}

// confirm is no unless somebody says yes.
func (q *questions) confirm(ctx context.Context, title, about string) (yes bool, err error) {
	err = q.ask(ctx, huh.NewConfirm().Title(title).Description(about).WithButtonAlignment(lipgloss.Left).Value(&yes))
	return yes && err == nil, err
}

// choose has the answer that is there chosen first.
func choose[T comparable](ctx context.Context, q *questions, title, about string, answer *T, options ...huh.Option[T]) error {
	return q.ask(ctx, huh.NewSelect[T]().Title(title).Description(about).Options(options...).Value(answer))
}

// flagText is a text whose answer a flag has.
type flagText struct {
	flag, title, about, example, suggested string
	check                                  func(string) error
	path                                   bool
}

// flags asks for those that nobody gave, and sets them.
func (q *questions) flags(cmd *cobra.Command, list ...flagText) error {
	var asked []text
	var names []string
	for _, one := range list {
		if cmd.Flags().Changed(one.flag) {
			continue
		}
		names = append(names, one.flag)
		asked = append(asked, text{title: one.title, about: one.about, example: one.example, answer: &one.suggested, check: one.check, path: one.path})
	}
	if len(asked) == 0 {
		return nil
	}
	if err := q.texts(cmd.Context(), asked...); err != nil {
		return err
	}
	for i, name := range names {
		if err := q.set(cmd, name, *asked[i].answer); err != nil {
			return err
		}
	}
	return nil
}

// set gives a flag its answer. An empty one leaves it as it is.
func (q *questions) set(cmd *cobra.Command, name, value string) error {
	q.asked = true
	if value == "" {
		return nil
	}
	return cmd.Flags().Set(name, value)
}

// lacksRequired says whether the command would be refused as it is.
func lacksRequired(cmd *cobra.Command) bool { return cmd.ValidateRequiredFlags() != nil }

// agreeToApply asks whether to make what was just shown. With a kind of name, such as
// "account ID", somebody has to type the name, since they cannot undo it. A script has
// --apply for this.
func agreeToApply(cmd *cobra.Command, kind, name string) (bool, error) {
	const unchanged = "Nothing was changed."
	q := questionsFor(cmd)
	if q == nil {
		notes(cmd, unchanged+" Add --apply to make this.")
		return false, nil
	}
	agrees := false
	if kind == "" {
		var err error
		if agrees, err = q.confirm(cmd.Context(), "Make this?", ""); err != nil {
			return false, err
		}
	} else {
		typed := ""
		if err := q.texts(cmd.Context(), text{title: "To make this, type the " + kind, about: "Some of it can't be undone. Leave it empty to stop.", answer: &typed}); err != nil {
			return false, err
		}
		if typed != "" && typed != name {
			return false, fmt.Errorf("the %s is %s, not %s", kind, name, typed)
		}
		agrees = typed == name
	}
	if !agrees {
		notes(cmd, unchanged)
		return false, nil
	}
	return true, cmd.Flags().Set("apply", "true")
}

// create shows the steps of something that a script makes at once, and asks a person
// whether to go on. yes is the flag that says so before.
func create(cmd *cobra.Command, yes bool, steps ...string) error {
	numbered(cmd, steps)
	q := questionsFor(cmd)
	if yes || q == nil {
		return nil
	}
	agrees, err := q.confirm(cmd.Context(), "Make this?", "")
	if err != nil {
		return err
	}
	if !agrees {
		return errStopped
	}
	return cmd.Flags().Set("yes", "true")
}

func numbered(cmd *cobra.Command, steps []string) {
	for i, step := range steps {
		tell(cmd)("%d. %s", i+1, step)
	}
}

func needed(value string) error {
	if value == "" {
		return errors.New("an answer is needed")
	}
	return nil
}

func questionTheme(isDark bool) *huh.Styles {
	t := huh.ThemeBase(isDark)
	t.Focused.Base = t.Focused.Base.BorderForeground(questionAccent.GetForeground())
	t.Focused.Title = terminalui.Title
	t.Focused.Description, t.Blurred.Description = terminalui.Muted, terminalui.Muted
	t.Focused.SelectSelector = questionAccent.SetString("› ")
	t.Focused.SelectedOption = questionAccent
	t.Focused.TextInput.Prompt, t.Focused.TextInput.Cursor = questionAccent, questionAccent
	t.Focused.FocusedButton = t.Focused.FocusedButton.Foreground(lipgloss.Color("231")).Background(lipgloss.Color("25"))
	t.Focused.ErrorIndicator, t.Focused.ErrorMessage = terminalui.Kernel.SetString(" *"), terminalui.Kernel
	return t
}

// shownForm is a form whose last frame can be erased. Bubble Tea loses its place
// if a frame gets shorter as the program ends, and leaves the form there.
type shownForm struct {
	form *huh.Form
	last string
}

func (f *shownForm) Init() tea.Cmd { return f.form.Init() }

func (f *shownForm) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		size.Width = max(size.Width, narrowestForm)
		msg = size
	}
	_, cmd := f.form.Update(msg)
	return f, cmd
}

func (f *shownForm) View() tea.View {
	if f.form.State == huh.StateNormal {
		f.last = f.form.View()
	}
	return tea.NewView(f.last)
}

// erase is for after the program, which leaves the cursor in the last line.
func (f *shownForm) erase(out io.Writer) error {
	up := ""
	if height := lipgloss.Height(f.last); height > 1 {
		up = ansi.CursorUp(height - 1)
	}
	_, err := io.WriteString(out, "\r"+up+ansi.EraseScreenBelow)
	return err
}

// say writes for a person. A terminal that is gone shows at the next question.
func (q *questions) say(lines ...string) {
	_, _ = lipgloss.Fprintln(q.out, strings.Join(lines, "\n"))
}

func (q *questions) step(number, of int, title string) {
	dots := questionAccent.Render(strings.Repeat("●", number)) + terminalui.Muted.Render(strings.Repeat("○", of-number))
	q.say(dots + "  " + terminalui.Title.Render(title) + terminalui.Muted.Render("  step "+strconv.Itoa(number)+" of "+strconv.Itoa(of)))
}

// done leaves an answer on the screen, since a form disappears.
func (q *questions) done(answers ...string) {
	given := slices.DeleteFunc(slices.Clone(answers), func(answer string) bool { return answer == "" })
	q.say(questionGood.Render("✓ ")+strings.Join(given, terminalui.Muted.Render(" · ")), "")
}

// rows is a box of names and values, one after the other.
func (q *questions) rows(pairs ...string) string {
	const names = 17
	value := lipgloss.NewStyle()
	if longest := lipgloss.Width(strings.Join(pairs, "\n")); q.width > 0 && longest+names+questionBox.GetHorizontalFrameSize() > q.width {
		value = value.Width(max(20, q.width-names-questionBox.GetHorizontalFrameSize()))
	}
	var lines []string
	for i := 0; i < len(pairs); i += 2 {
		lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, terminalui.Muted.Width(names).Render(pairs[i]), value.Render(pairs[i+1])))
	}
	return questionBox.Render(strings.Join(lines, "\n"))
}
