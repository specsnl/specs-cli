package template

import (
	"maps"
	"slices"
	"testing"

	"github.com/specsnl/specs-cli/internal/specs"
)

func TestResolveReferencedDefaults_DoesNotMutateInput(t *testing.T) {
	input := map[string]any{
		"Name": "My App",
		"Slug": "{{ .Name | toKebabCase }}",
	}
	// Take a snapshot of the template expression before calling.
	originalSlug := input["Slug"]

	fm := FuncMap(Config{})

	result, _, err := resolveReferencedDefaults(input, fm, specs.DefaultDelimiters)
	if err != nil {
		t.Fatalf("resolveReferencedDefaults: %v", err)
	}

	// The input map must not have been modified.
	if input["Slug"] != originalSlug {
		t.Errorf("input[Slug] was mutated: got %q, want %q", input["Slug"], originalSlug)
	}

	// The returned map must have the resolved value.
	if result["Slug"] != "my-app" {
		t.Errorf("result[Slug] = %q, want %q", result["Slug"], "my-app")
	}
}

func TestResolveReferencedDefaults_NoRefs_ReturnsSameMap(t *testing.T) {
	input := map[string]any{"Name": "plain"}
	fm := FuncMap(Config{})

	result, _, err := resolveReferencedDefaults(input, fm, specs.DefaultDelimiters)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// When there are no template refs, the original map may be returned as-is.
	if result["Name"] != "plain" {
		t.Errorf("result[Name] = %q, want %q", result["Name"], "plain")
	}
}

func TestReferencedDefaults_Resolve(t *testing.T) {
	schema := map[string]any{
		"Name":        "acme",
		"Slug":        "{{ .Name | toKebabCase }}",
		"Package":     "{{ .Slug }}-pkg",
		"Description": "The {{ .Name }} package.",
	}

	tests := []struct {
		name      string
		overrides map[string]any
		want      map[string]any
	}{
		{
			name: "no overrides keeps the rendered defaults",
			want: map[string]any{"Slug": "acme", "Package": "acme-pkg", "Description": "The acme package."},
		},
		{
			name:      "the whole chain follows an overridden root",
			overrides: map[string]any{"Name": "Big Widget"},
			want:      map[string]any{"Slug": "big-widget", "Package": "big-widget-pkg", "Description": "The Big Widget package."},
		},
		{
			name:      "an overridden referenced default wins and its dependents follow it",
			overrides: map[string]any{"Name": "Big Widget", "Slug": "custom"},
			want:      map[string]any{"Slug": "custom", "Package": "custom-pkg", "Description": "The Big Widget package."},
		},
		{
			name:      "an overridden leaf wins",
			overrides: map[string]any{"Name": "Big Widget", "Description": "Mine."},
			want:      map[string]any{"Slug": "big-widget", "Package": "big-widget-pkg", "Description": "Mine."},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, defaults, err := resolveReferencedDefaults(schema, FuncMap(Config{}), specs.DefaultDelimiters)
			if err != nil {
				t.Fatalf("resolveReferencedDefaults: %v", err)
			}

			ctx = maps.Clone(ctx)
			keep := make(map[string]bool)

			for k, v := range tt.overrides {
				ctx[k] = v
				keep[k] = true
			}

			if err := defaults.Resolve(ctx, keep); err != nil {
				t.Fatalf("Resolve: %v", err)
			}

			for k, want := range tt.want {
				if ctx[k] != want {
					t.Errorf("ctx[%s] = %q, want %q", k, ctx[k], want)
				}
			}
		})
	}
}

func TestReferencedDefaults_Deps(t *testing.T) {
	_, defaults, err := resolveReferencedDefaults(map[string]any{
		"Name": "acme",
		"Slug": "{{ .Name | toKebabCase }}",
	}, FuncMap(Config{}), specs.DefaultDelimiters)
	if err != nil {
		t.Fatalf("resolveReferencedDefaults: %v", err)
	}

	if got := defaults.Deps("Slug"); !slices.Equal(got, []string{"Name"}) {
		t.Errorf("Deps(Slug) = %v, want [Name]", got)
	}

	if got := defaults.Deps("Name"); got != nil {
		t.Errorf("Deps(Name) = %v, want nil", got)
	}
}

func TestReferencedDefaults_NilIsANoOp(t *testing.T) {
	var defaults *ReferencedDefaults

	ctx := map[string]any{"Name": "acme"}
	if err := defaults.Resolve(ctx, nil); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	if defaults.Deps("Name") != nil {
		t.Error("Deps on nil ReferencedDefaults returned a value")
	}
}
