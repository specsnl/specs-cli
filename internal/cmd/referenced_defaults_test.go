package cmd

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	pkgtemplate "github.com/specsnl/specs-cli/internal/template"
)

const describedProject = "Name: acme\nDescription: \"The {{ .Name }} package.\"\n"

func TestTemplateUse_ReferencedDefaultFollowsGivenValues(t *testing.T) {
	tests := []struct {
		name    string
		project string
		content string
		values  string
		args    []string
		want    string
	}{
		{
			name: "defaults",
			want: "acme|The acme package.",
		},
		{
			name: "--arg",
			args: []string{"Name=widget"},
			want: "widget|The widget package.",
		},
		{
			name:   "--values",
			values: `{"Name":"widget"}`,
			want:   "widget|The widget package.",
		},
		{
			name:   "--values with the referenced default given",
			values: `{"Name":"widget","Description":"Mine."}`,
			want:   "widget|Mine.",
		},
		{
			name:   "--arg beats --values",
			values: `{"Name":"widget"}`,
			args:   []string{"Name=gadget"},
			want:   "gadget|The gadget package.",
		},
		{
			name:    "a chain follows its root",
			project: "Name: Acme\nSlug: \"{{ .Name | toKebabCase }}\"\nPackage: \"{{ .Slug }}-pkg\"\n",
			content: "{{ .Slug }}|{{ .Package }}",
			args:    []string{"Name=Big Widget"},
			want:    "big-widget|big-widget-pkg",
		},
		{
			name:    "a given link of a chain wins and its dependents follow it",
			project: "Name: Acme\nSlug: \"{{ .Name | toKebabCase }}\"\nPackage: \"{{ .Slug }}-pkg\"\n",
			content: "{{ .Slug }}|{{ .Package }}",
			args:    []string{"Name=Big Widget", "Slug=custom"},
			want:    "custom|custom-pkg",
		},
		{
			name:    "a select takes its first option",
			project: "Kind: [library, app]\nDescription: \"A {{ .Kind }}.\"\n",
			content: "{{ .Description }}",
			want:    "A library.",
		},
		{
			name:    "a select given by --arg",
			project: "Kind: [library, app]\nDescription: \"A {{ .Kind }}.\"\n",
			content: "{{ .Description }}",
			args:    []string{"Kind=app"},
			want:    "A app.",
		},
		{
			name:    "a bool given by --arg",
			project: "Private: false\nVisibility: \"{{ if .Private }}private{{ else }}public{{ end }}\"\n",
			content: "{{ .Visibility }}",
			args:    []string{"Private=true"},
			want:    "private",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project, content := tt.project, tt.content
			if project == "" {
				project, content = describedProject, "{{ .Name }}|{{ .Description }}"
			}

			dir := t.TempDir()
			buildMinimalTemplate(t, dir, project, "out.txt", content)

			opts := executeOpts{useDefaults: true, argPairs: tt.args}

			if tt.values != "" {
				opts.valuesFile = filepath.Join(t.TempDir(), "values.json")
				if err := os.WriteFile(opts.valuesFile, []byte(tt.values), 0644); err != nil {
					t.Fatal(err)
				}
			}

			target := t.TempDir()
			if err := NewApp().executeTemplate(dir, target, opts); err != nil {
				t.Fatalf("executeTemplate: %v", err)
			}

			got, err := os.ReadFile(filepath.Join(target, "out.txt"))
			if err != nil {
				t.Fatal(err)
			}

			if string(got) != tt.want {
				t.Errorf("rendered %q, want %q", got, tt.want)
			}
		})
	}
}

// promptPass is what one prompt pass showed: each key with its pre-fill.
type promptPass map[string]any

// answerPrompts returns a prompter that records each pass and types the given
// answers over the pre-fill; fields without an answer keep their pre-fill.
func answerPrompts(answers map[string]string, passes *[]promptPass) prompter {
	return prompter{
		allowed: true,
		answer: func(fields []huh.Field) error {
			pass := make(promptPass, len(fields))

			for _, field := range fields {
				pass[field.GetKey()] = field.GetValue()

				answer, ok := answers[field.GetKey()]
				if !ok {
					continue
				}

				field.Focus()
				field.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})

				for _, r := range answer {
					field.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
				}

				field.Blur()
			}

			*passes = append(*passes, pass)

			return nil
		},
	}
}

func promptTemplate(t *testing.T, project, content string, p prompter, given map[string]any) map[string]any {
	t.Helper()

	dir := t.TempDir()
	buildMinimalTemplate(t, dir, project, "out.txt", content)

	tmpl, err := pkgtemplate.Get(dir, pkgtemplate.Config{})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	ctx := maps.Clone(tmpl.Context)
	resolveSelectDefaults(ctx)

	provided := make(map[string]bool)

	for k, v := range given {
		ctx[k] = v
		provided[k] = true
	}

	if err := promptContext(p, ctx, tmpl.Context, tmpl.Conditionals, tmpl.Referenced, tmpl.Defaults, provided, map[string]string{}); err != nil {
		t.Fatalf("promptContext: %v", err)
	}

	if err := tmpl.Defaults.Resolve(ctx, provided); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	return ctx
}

func TestPromptContext_ReferencedDefaultPrefilledFromAnswer(t *testing.T) {
	var passes []promptPass

	ctx := promptTemplate(t, describedProject, "{{ .Name }}|{{ .Description }}",
		answerPrompts(map[string]string{"Name": "widget"}, &passes), nil)

	want := []promptPass{
		{"Name": "acme"},
		{"Description": "The widget package."},
	}

	if !slices.EqualFunc(passes, want, maps.Equal) {
		t.Errorf("prompt passes = %v, want %v", passes, want)
	}

	if ctx["Name"] != "widget" || ctx["Description"] != "The widget package." {
		t.Errorf("ctx = %v, want the answer and the pre-fill that follows it", ctx)
	}
}

func TestPromptContext_ReferencedDefaultAnswerWins(t *testing.T) {
	var passes []promptPass

	ctx := promptTemplate(t, describedProject, "{{ .Name }}|{{ .Description }}",
		answerPrompts(map[string]string{"Name": "widget", "Description": "Mine."}, &passes), nil)

	if ctx["Description"] != "Mine." {
		t.Errorf("Description = %q, want the answer %q", ctx["Description"], "Mine.")
	}
}

func TestPromptContext_ChainThroughAnUnpromptedDefault(t *testing.T) {
	var passes []promptPass

	// Slug is not used in the template, so it is never asked, but Package still
	// waits for Name through it.
	ctx := promptTemplate(t,
		"Name: Acme\nSlug: \"{{ .Name | toKebabCase }}\"\nPackage: \"{{ .Slug }}-pkg\"\n",
		"{{ .Name }}|{{ .Package }}",
		answerPrompts(map[string]string{"Name": "Big Widget"}, &passes), nil)

	want := []promptPass{
		{"Name": "Acme"},
		{"Package": "big-widget-pkg"},
	}

	if !slices.EqualFunc(passes, want, maps.Equal) {
		t.Errorf("prompt passes = %v, want %v", passes, want)
	}

	if ctx["Slug"] != "big-widget" {
		t.Errorf("Slug = %q, want it to follow the answer", ctx["Slug"])
	}
}

func TestPromptContext_ReferencedDefaultPrefilledFromArg(t *testing.T) {
	var passes []promptPass

	promptTemplate(t, describedProject, "{{ .Name }}|{{ .Description }}",
		answerPrompts(nil, &passes), map[string]any{"Name": "widget"})

	want := []promptPass{{"Description": "The widget package."}}

	if !slices.EqualFunc(passes, want, maps.Equal) {
		t.Errorf("prompt passes = %v, want %v", passes, want)
	}
}

func TestPromptContext_SelectIsAskedWithItsFirstOption(t *testing.T) {
	const (
		project = "UseLinear: false\nTracker: [github, linear]\n"
		content = "{{ if .UseLinear }}{{ .Tracker }}{{ end }}"
	)

	tests := []struct {
		name      string
		useLinear bool
		want      []promptPass
	}{
		{"condition met", true, []promptPass{{"Tracker": "github"}}},
		{"condition not met", false, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var passes []promptPass

			ctx := promptTemplate(t, project, content,
				answerPrompts(nil, &passes), map[string]any{"UseLinear": tt.useLinear})

			if !slices.EqualFunc(passes, tt.want, maps.Equal) {
				t.Errorf("prompt passes = %v, want %v", passes, tt.want)
			}

			if ctx["Tracker"] != "github" {
				t.Errorf("Tracker = %v, want the first option", ctx["Tracker"])
			}
		})
	}
}

// Without a terminal the refusal still names every missing key, including the
// referenced defaults that would have waited for an answer.
func TestTemplateUse_NoTerminal_NamesReferencedDefaultsToo(t *testing.T) {
	withTempRegistry(t)

	src := t.TempDir()
	buildMinimalTemplate(t, src, describedProject, "out.txt", "{{ .Name }}|{{ .Description }}")

	err := saveAndUse(t, src, "tpl", t.TempDir())
	if err == nil {
		t.Fatal("expected an error when values are missing and nothing can be prompted")
	}

	if !strings.Contains(err.Error(), "missing values for: Description, Name") {
		t.Errorf("error = %q, want it to name both missing keys", err)
	}
}
