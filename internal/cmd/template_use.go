package cmd

import (
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/specsnl/specs-cli/internal/hooks"
	"github.com/specsnl/specs-cli/internal/specs"
	pkgtemplate "github.com/specsnl/specs-cli/internal/template"
	"github.com/specsnl/specs-cli/internal/util/osutil"
	"github.com/specsnl/specs-cli/internal/util/validate"
	"github.com/specsnl/specs-cli/internal/util/values"
)

type executeOpts struct {
	valuesFile      string
	argPairs        []string
	useDefaults     bool
	noHooks         bool
	continueOnError bool
	allowHooks      bool // override safe-mode hook suppression
	yes             bool // skip interactive confirmation for remote hook execution
	remote          bool // set programmatically when source is a remote repository
	// origin is where an unregistered template comes from; nil reads it from the metadata.
	origin *pkgtemplate.Origin
	// renderErrorHint tells the user how to see every render error; empty prints nothing.
	renderErrorHint string
}

func validateHint(templatePath string) string {
	return fmt.Sprintf("run 'specs template validate %s' to see all issues", templatePath)
}

func newTemplateUseCmd(app *App) *cobra.Command {
	var opts executeOpts

	cmd := &cobra.Command{
		Use:   "use <name> <target-dir>",
		Short: "Execute a registered template",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, targetDir := args[0], args[1]

			if err := validate.Name(name); err != nil {
				return err
			}

			templateRoot := specs.TemplatePath(name)
			if _, err := os.Stat(templateRoot); os.IsNotExist(err) {
				return fmt.Errorf("%w: %s", specs.ErrTemplateNotFound, name)
			}

			opts.renderErrorHint = validateHint(templateRoot)

			return app.executeTemplate(templateRoot, targetDir, opts)
		},
	}

	cmd.Flags().StringVar(&opts.valuesFile, "values", "", "JSON file of pre-filled values")
	cmd.Flags().StringArrayVar(&opts.argPairs, "arg", nil, "Key=Value pair (repeatable)")
	cmd.Flags().BoolVar(&opts.useDefaults, "use-defaults", false, "Skip prompts; use schema defaults")
	cmd.Flags().BoolVar(&opts.noHooks, "no-hooks", false, "Skip pre/post-use hooks")
	cmd.Flags().BoolVar(&opts.continueOnError, "continue-on-error", false, "Warn and copy files verbatim on render errors instead of aborting")
	cmd.Flags().BoolVar(&opts.allowHooks, "allow-hooks", false, "Allow hooks even when --safe-mode is set")
	cmd.Flags().BoolVar(&opts.yes, "yes", false, "Skip interactive confirmation for remote hook execution")

	return cmd
}

// executeTemplate is the shared execution logic reused by `specs template use`
// and `specs use`.
func (a *App) executeTemplate(templateRoot, targetDir string, opts executeOpts) error {
	cfg := a.templateConfig()
	cfg.ContinueOnRenderError = opts.continueOnError
	// Inject the running CLI version so Get() can enforce a template's __specs__version
	// constraint. Covers both `specs use` and `specs template use`, which share this path.
	cfg.Version = Version

	meta, err := pkgtemplate.LoadMetadata(templateRoot)
	if err != nil {
		slog.Debug("failed to parse template metadata", "template", templateRoot, "error", err)
	}

	cfg.RejectEscapingPaths = opts.remote || meta.IsRemote()

	tmpl, err := pkgtemplate.Get(templateRoot, cfg)
	if err != nil {
		return err
	}

	if opts.origin != nil {
		tmpl.Origin = *opts.origin
	} else {
		tmpl.Origin = registeredOrigin(meta)
	}

	rawConfig, err := pkgtemplate.LoadProjectFile(templateRoot)
	if err != nil {
		return err
	}

	h, err := hooks.Load(templateRoot, rawConfig, a.HookEnvPrefix)
	if err != nil {
		return err
	}

	ctx := maps.Clone(tmpl.Context)
	// Only the schema's own selects: a list given by --values, merged in below, is kept as given.
	resolveSelectDefaults(ctx)

	// provided marks the keys the user gave a value for: by --values, --arg or a prompt
	// answer. Referenced defaults are rendered again from these, never over them.
	provided := make(map[string]bool)
	// finalSource tracks the winning source for each context key, overwritten as values flow
	// through values_file → arg_flag → prompt → default. Logged in a single batch before
	// ApplyComputed so each key appears only once with its final source.
	finalSource := make(map[string]string)

	if opts.valuesFile != "" {
		fileVals, err := values.LoadFile(opts.valuesFile)
		if err != nil {
			return err
		}

		for k, v := range fileVals {
			if specs.IsReservedName(k) {
				return fmt.Errorf("%w: %q (from --values)", specs.ErrReservedVariableName, k)
			}

			fileVals[k] = values.RestoreInts(v, tmpl.Context[k])
			provided[k] = true
			finalSource[k] = "values_file"
		}

		ctx = values.Merge(ctx, fileVals)
	}

	for _, pair := range opts.argPairs {
		k, v, err := values.ParseArg(pair)
		if err != nil {
			return err
		}

		if specs.IsReservedName(k) {
			return fmt.Errorf("%w: %q (from --arg)", specs.ErrReservedVariableName, k)
		}

		ctx[k], err = values.Convert(k, v, tmpl.Context[k])
		if err != nil {
			return err
		}

		provided[k] = true
		finalSource[k] = "arg_flag"
	}

	if !opts.useDefaults {
		if err := promptContext(a.prompter(), ctx, tmpl.Context, tmpl.Conditionals, tmpl.Referenced, tmpl.Defaults, provided, finalSource); err != nil {
			return err
		}
	} else {
		for k := range tmpl.Referenced {
			if !provided[k] {
				finalSource[k] = "default"
			}
		}
	}

	if err := tmpl.Defaults.Resolve(ctx, provided); err != nil {
		return err
	}

	for _, k := range sortedKeys(finalSource) {
		slog.Debug("context key resolved", "key", k, "source", finalSource[k])
	}

	ctx, err = pkgtemplate.ApplyComputed(ctx, tmpl.ComputedDefs, tmpl.FuncMap(), tmpl.Delims())
	if err != nil {
		return err
	}

	skipHooks := (a.SafeMode && !opts.allowHooks) || opts.noHooks

	if !skipHooks && opts.remote && (h.HasPreUse() || h.HasPostUse()) {
		confirmed, err := a.confirmRemoteHooks(h, ctx, tmpl, opts.yes)
		if err != nil {
			return err
		}

		if !confirmed {
			skipHooks = true
		}
	}

	if !skipHooks && h.HasPreUse() {
		a.Output.Info("running pre-use hook…")

		if err := h.Run("pre-use", templateRoot, ctx, tmpl.FuncMap(), tmpl.Delims()); err != nil {
			return err
		}
	}

	tmp, err := os.MkdirTemp("", "specs-use-*")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(tmp); err != nil {
			a.Output.Warn("failed to remove temp dir %s: %v", tmp, err)
		}
	}()

	tmpl.Context = ctx
	if err := tmpl.Execute(tmp); err != nil {
		return err
	}

	a.warnSkippedLinks(tmpl.LinkWarnings)
	a.warnSkippedPaths(tmpl.PathWarnings)

	if len(tmpl.Warnings) > 0 {
		for _, w := range tmpl.Warnings {
			if w.Skipped {
				a.Output.Warn("%s: skipped due to render error in its name: %v", path.Join(specs.TemplateDirFile, w.Path), w.Err)
				continue
			}

			a.Output.Warn("%s: copied verbatim due to render error: %v", w.Path, w.Err)

			if w.Preview != "" {
				a.Output.Warn("  %s: first 80 chars: %s", filepath.Join(targetDir, w.Path), w.Preview)
			}
		}

		if opts.renderErrorHint != "" {
			a.Output.Warn("%s", opts.renderErrorHint)
		}
	}

	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return err
	}

	skipped, err := osutil.CopyDir(tmp, targetDir)
	if err != nil {
		return err
	}

	a.warnSkippedLinks(skipped)

	if !skipHooks && h.HasPostUse() {
		a.Output.Info("running post-use hook…")

		if err := h.Run("post-use", targetDir, ctx, tmpl.FuncMap(), tmpl.Delims()); err != nil {
			return err
		}
	}

	a.Output.Info("done — files written to %s", targetDir)

	return nil
}

func (a *App) warnSkippedLinks(links []*osutil.LinkError) {
	for _, link := range links {
		a.Output.Warn("skipped symlink %v", link)
	}
}

func (a *App) warnSkippedPaths(paths []*pkgtemplate.PathError) {
	for _, p := range paths {
		a.Output.Warn("skipped %v", p)
	}
}

// confirmRemoteHooks displays the rendered hook commands from a remote template and
// asks for interactive confirmation. Returns (true, nil) when hooks should run,
// (false, nil) when the user declined, or (false, err) on a prompt error.
// When autoYes is true the prompt is skipped and hooks are always confirmed.
func (a *App) confirmRemoteHooks(h *hooks.Hooks, ctx map[string]any, tmpl *pkgtemplate.Template, autoYes bool) (bool, error) {
	a.Output.Warn("remote template defines hooks — review before executing:")

	for _, trigger := range []string{"pre-use", "post-use"} {
		rendered, err := h.Rendered(trigger, ctx, tmpl.FuncMap(), tmpl.Delims())
		if err != nil {
			return false, fmt.Errorf("rendering %s hooks for preview: %w", trigger, err)
		}

		for _, cmd := range rendered {
			a.Output.Warn("  %s: %s", trigger, strings.TrimSpace(cmd))
		}
	}

	if autoYes {
		return true, nil
	}

	p := a.prompter()

	// Declining is the safe answer to a question that cannot be asked: the
	// template is still applied, only its hooks are skipped. Failing here would
	// break every CI job using a remote template that happens to define one.
	if !p.canPrompt() {
		a.Output.Warn("cannot ask for confirmation: %s — skipping hooks (pass --yes to run them)", p.refusal)

		return false, nil
	}

	var proceed bool
	if err := p.run(huh.NewForm(huh.NewGroup(
		huh.NewConfirm().Title("Allow hook execution?").Value(&proceed),
	))); err != nil {
		return false, fmt.Errorf("hook confirmation: %w", err)
	}

	return proceed, nil
}

// prompter carries what an interactive form needs: the streams it is drawn
// through, and whether it may be drawn at all.
//
// It is a value rather than a reference to the App because promptContext and
// runPromptPass are pure functions over a template's schema — the streams are
// the only thing they need from the command.
type prompter struct {
	stdin  io.Reader
	stderr io.Writer
	// allowed is false when there is nothing that could answer a form; refusal
	// says why, for the error.
	allowed bool
	refusal string
	// answer, when set, fills in the fields of a prompt pass instead of drawing
	// them: tests answer the questions without a terminal.
	answer func(fields []huh.Field) error
}

func (a *App) prompter() prompter {
	return prompter{
		stdin:   a.Stdin,
		stderr:  a.Stderr,
		allowed: a.canPrompt(),
		refusal: a.promptRefusal(),
	}
}

func (p prompter) canPrompt() bool { return p.allowed }

// run draws form reading from stdin and writing to stderr — never stdout, which
// carries the product. A form is narration by any reading: nobody wants its
// cursor movement in `specs template use … > out.txt`, and it would corrupt
// -o json.
func (p prompter) run(form *huh.Form) error {
	return form.WithInput(p.stdin).WithOutput(p.stderr).Run()
}

// ask draws the fields of a prompt pass and waits for the answers.
func (p prompter) ask(fields []huh.Field) error {
	if p.answer != nil {
		return p.answer(fields)
	}

	return p.run(newPromptForm(fields))
}

// cannotPrompt reports that keys could not be asked for, naming them and how to
// supply them instead. This is what turns a silent hang in CI into an immediate
// failure whose log says what to do.
func (p prompter) cannotPrompt(keys []string) error {
	return fmt.Errorf("%w: %s\nmissing values for: %s\nprovide them with --arg Key=Value, with --values, or take the schema defaults with --use-defaults",
		specs.ErrCannotPrompt, p.refusal, strings.Join(keys, ", "))
}

// promptContext prompts the user for schema variables not already in provided,
// and adds every key it prompts for to provided.
//
// Only variables present in referenced are considered — schema variables not
// referenced anywhere in the template files or computed expressions are skipped.
//
// Variables are prompted in rounds, one dependency layer at a time. A variable
// is ready once the gate variables of its condition and the variables its
// referenced default uses are final. Before each round the referenced defaults
// are rendered again from the answers so far, so a pre-fill follows them; then
// the conditions of the ready variables are evaluated against ctx and the
// needed ones are prompted. This correctly handles nested eq/ne gates where the
// gate variable is itself conditional, and chains of referenced defaults.
func promptContext(
	p prompter,
	ctx map[string]any,
	schema map[string]any,
	conds pkgtemplate.Conditionals,
	referenced map[string]bool,
	defaults *pkgtemplate.ReferencedDefaults,
	provided map[string]bool,
	finalSource map[string]string,
) error {
	remaining := make(map[string]bool) // keys to prompt for that are not yet resolved

	for k := range schema {
		if referenced[k] && !provided[k] {
			remaining[k] = true
		}
	}

	// final reports whether k's value can no longer change: it was given, or it
	// will never be prompted and every value its default references is final.
	var final func(k string) bool

	final = func(k string) bool {
		if provided[k] {
			return true
		}

		if _, inSchema := schema[k]; !inSchema {
			return true
		}

		if remaining[k] {
			return false
		}

		for _, dep := range defaults.Deps(k) {
			if !final(dep) {
				return false
			}
		}

		return true
	}

	for len(remaining) > 0 {
		var ready []string

		for k := range remaining {
			var deps []string

			// Without a terminal nothing is asked, so no pre-fill needs to wait:
			// the refusal then names every missing key at once.
			if p.canPrompt() {
				deps = defaults.Deps(k)
			}

			if cond, conditional := conds[k]; conditional {
				deps = append(slices.Clone(deps), cond.Keys()...)
			}

			if !slices.ContainsFunc(deps, func(dep string) bool { return !final(dep) }) {
				ready = append(ready, k)
			}
		}

		if len(ready) == 0 {
			break // no progress: remaining keys have unresolvable dependencies
		}

		sort.Strings(ready)

		if err := defaults.Resolve(ctx, provided); err != nil {
			return err
		}

		var toPrompt []string

		for _, k := range ready {
			if cond, conditional := conds[k]; !conditional || cond.Eval(ctx) {
				toPrompt = append(toPrompt, k)
			}
		}

		if err := runPromptPass(p, ctx, schema, toPrompt, provided, finalSource); err != nil {
			return err
		}

		for _, k := range ready {
			delete(remaining, k)
		}

		for _, k := range toPrompt {
			provided[k] = true
		}
	}

	return nil
}

// runPromptPass builds a huh form for the given keys and runs it.
// Results are written back into ctx and finalSource is updated with source="prompt".
//
// When there is nothing that could answer the form, it returns an error naming
// every key it would have asked for rather than blocking on a read nobody will
// answer. See prompter.cannotPrompt.
func runPromptPass(
	p prompter,
	ctx map[string]any,
	schema map[string]any,
	keys []string,
	provided map[string]bool,
	finalSource map[string]string,
) error {
	var (
		fields []huh.Field
		// asked names the keys fields were built for, in the order keys arrives —
		// already alphabetical — so the refusal below can list them.
		asked []string
	)

	stringResults := make(map[string]*string)
	boolResults := make(map[string]*bool)

	for _, key := range keys {
		if provided[key] {
			continue
		}

		before := len(fields)
		defaultVal := schema[key]

		switch v := defaultVal.(type) {
		case string:
			current := v
			if s, ok := ctx[key].(string); ok {
				current = s
			}

			ptr := new(string)
			*ptr = current
			stringResults[key] = ptr
			fields = append(fields, huh.NewInput().
				Key(key).
				Title(key).
				Value(ptr).
				Description("default: "+current),
			)

		case bool:
			current := v
			if b, ok := ctx[key].(bool); ok {
				current = b
			}

			ptr := new(bool)
			*ptr = current
			boolResults[key] = ptr
			fields = append(fields, huh.NewConfirm().
				Key(key).
				Title(key).
				Value(ptr),
			)

		case []any:
			opts := toStringOptions(v)
			if len(opts) == 0 {
				continue
			}

			selected := opts[0]
			if s, ok := ctx[key].(string); ok {
				selected = s
			}

			ptr := new(string)
			*ptr = selected
			stringResults[key] = ptr
			fields = append(fields, huh.NewSelect[string]().
				Key(key).
				Title(key).
				Options(huh.NewOptions(opts...)...).
				Value(ptr),
			)
		}

		if len(fields) > before {
			asked = append(asked, key)
		}
	}

	if len(fields) == 0 {
		return nil
	}

	if !p.canPrompt() {
		return p.cannotPrompt(asked)
	}

	if err := p.ask(fields); err != nil {
		return err
	}

	for k, ptr := range stringResults {
		ctx[k] = *ptr
		finalSource[k] = "prompt"
	}

	for k, ptr := range boolResults {
		ctx[k] = *ptr
		finalSource[k] = "prompt"
	}

	return nil
}

// newPromptForm puts each field on a page of its own, drawn by promptLayout.
//
// A single group holding every field is not an option: huh fits a group taller
// than the terminal into a scrolling viewport, but in v2.0.3 it draws that
// viewport one line taller than the terminal, and the renderer cuts off what
// does not fit.
func newPromptForm(fields []huh.Field) *huh.Form {
	return (&promptLayout{fields: fields}).form()
}

// promptLayout is a huh.Layout that draws the focused page, the page before it,
// as many pages after it as fit, and then earlier pages while room is left.
type promptLayout struct {
	fields []huh.Field
	groups []*huh.Group
	// height is the terminal's, recorded by filter; 0 until it is known.
	height int
	// resized is set by filter and cleared once View has fitted the pages.
	resized bool
}

func (l *promptLayout) form() *huh.Form {
	l.groups = make([]*huh.Group, len(l.fields))
	for i, field := range l.fields {
		l.groups[i] = huh.NewGroup(field)
	}

	return huh.NewForm(l.groups...).
		WithLayout(l).
		WithProgramOptions(tea.WithFilter(l.filter)).
		WithViewHook(useAltScreen)
}

// useAltScreen draws the prompts on the alternate screen. Drawn inline, a resize
// lets the terminal move lines of the form into its scrollback and back, and
// every shrink and grow leaves another copy of the top question behind.
func useAltScreen(v tea.View) tea.View {
	v.AltScreen = true

	return v
}

// filter records the terminal height. The message itself must pass unchanged:
// the renderer sizes its frame from the same message, after the filter.
func (l *promptLayout) filter(_ tea.Model, msg tea.Msg) tea.Msg {
	size, ok := msg.(tea.WindowSizeMsg)
	if !ok {
		return msg
	}

	l.height = size.Height
	l.resized = true

	// huh shrinks a field that does not fit — a long select — but never grows
	// it back, so a terminal that was briefly short would leave the field cut
	// off for the rest of the form.
	for _, field := range l.fields {
		field.WithHeight(0)
	}

	return msg
}

func (l *promptLayout) View(f *huh.Form) string {
	// huh fits each page and its help line into the terminal height, but View
	// puts a blank line between the two, so a page that needs all of it — a
	// long select — is shrunk by one more line. Fields only ever shrink here.
	if l.resized && l.height > 0 {
		for _, group := range l.groups {
			group.WithHeight(max(l.height-1, 1))
		}

		l.resized = false
	}

	current := l.focused(f)
	footer := l.groups[current].Footer()

	pages := make([]string, len(l.groups))
	heights := make([]int, len(l.groups))

	for i, group := range l.groups {
		pages[i] = group.Content()
		heights[i] = lipgloss.Height(pages[i])
	}

	budget := 0
	if l.height > 0 {
		budget = l.height
		if footer != "" {
			budget -= lipgloss.Height(footer) + 1
		}
	}

	first, last := promptWindow(heights, current, budget)
	view := strings.Join(pages[first:last+1], "\n\n")

	if footer != "" {
		view += "\n\n" + footer
	}

	return view
}

func (l *promptLayout) GroupWidth(_ *huh.Form, _ *huh.Group, width int) int {
	return width
}

func (l *promptLayout) focused(f *huh.Form) int {
	focused := f.GetFocusedField()

	for i, field := range l.fields {
		if field == focused {
			return i
		}
	}

	return 0
}

// promptWindow returns the first and last page to draw around current, given
// the height of each page and the lines available. Pages are separated by a
// blank line. The current page is always drawn, even when it does not fit.
func promptWindow(heights []int, current, budget int) (first, last int) {
	first, last = current, current
	used := heights[current]

	fits := func(i int) bool { return used+1+heights[i] <= budget }

	if first > 0 && fits(first-1) {
		first--
		used += 1 + heights[first]
	}

	for last+1 < len(heights) && fits(last+1) {
		last++
		used += 1 + heights[last]
	}

	for first > 0 && fits(first-1) {
		first--
		used += 1 + heights[first]
	}

	return first, last
}

// sortedKeys returns map keys in alphabetical order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// resolveSelectDefaults replaces any []any value in ctx with its first string element,
// the option runPromptPass preselects: a select that is never asked for has that value.
func resolveSelectDefaults(ctx map[string]any) {
	for k, v := range ctx {
		if arr, ok := v.([]any); ok {
			if opts := toStringOptions(arr); len(opts) > 0 {
				ctx[k] = opts[0]
			}
		}
	}
}

// toStringOptions coerces a []any (from YAML) to a []string, skipping non-strings.
func toStringOptions(v []any) []string {
	opts := make([]string, 0, len(v))

	for _, item := range v {
		if s, ok := item.(string); ok {
			opts = append(opts, s)
		}
	}

	return opts
}
