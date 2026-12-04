package template

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	texttemplate "text/template"
	"text/template/parse"

	"github.com/Masterminds/semver/v3"
	"gopkg.in/yaml.v3"

	"github.com/specsnl/specs-cli/internal/specs"
)

// LoadUserContext loads project.yaml (or project.json as fallback) from templateRoot.
// It strips the reserved "computed" and "hooks" top-level keys, then resolves any
// referenced defaults (string values containing the left delimiter) in topological order.
// Returns the user input map, the referenced defaults as written and the raw computed
// definitions separately.
func LoadUserContext(templateRoot string, funcMap texttemplate.FuncMap, delims specs.Delimiters) (userCtx map[string]any, defaults *ReferencedDefaults, computedDefs map[string]string, err error) {
	raw, err := LoadProjectFile(templateRoot)
	if err != nil {
		return nil, nil, nil, err
	}

	if err := CheckReservedNames(raw); err != nil {
		return nil, nil, nil, err
	}

	computedDefs, err = extractComputed(raw)
	if err != nil {
		return nil, nil, nil, err
	}

	delete(raw, "hooks")                      // consumed by the hook runner, not a template variable
	delete(raw, specs.ProjectDelimitersKey)   // consumed by Get(); must not appear as a user variable
	delete(raw, specs.ProjectSpecsVersionKey) // consumed by Get(); must not appear as a user variable

	userCtx, defaults, err = resolveReferencedDefaults(raw, funcMap, delims)

	return userCtx, defaults, computedDefs, err
}

// ExtractProjectDelimiters reads project.yaml and returns the delimiters configured
// under the __delimiters key, falling back to fallback when the key is absent.
// Returns an error if __delimiters is present but malformed.
func ExtractProjectDelimiters(templateRoot string, fallback specs.Delimiters) (specs.Delimiters, error) {
	raw, err := LoadProjectFile(templateRoot)
	if err != nil {
		return fallback, err
	}

	v, ok := raw[specs.ProjectDelimitersKey]
	if !ok {
		return fallback, nil
	}

	m, ok := v.(map[string]any)
	if !ok {
		return fallback, specs.ErrInvalidDelimiters
	}

	left, leftOK := m["left"].(string)
	right, rightOK := m["right"].(string)

	if !leftOK || !rightOK || left == "" || right == "" {
		return fallback, specs.ErrInvalidDelimiters
	}

	return specs.Delimiters{Left: left, Right: right}, nil
}

// ExtractSpecsVersion reads project.yaml and returns the semver constraint configured
// under the __specs__version key, together with the raw constraint string.
// It returns (nil, "", nil) when the key is absent. It returns ErrInvalidSpecsVersion
// when the key is present but is not a string or is not a parseable constraint.
func ExtractSpecsVersion(templateRoot string) (constraint *semver.Constraints, raw string, err error) {
	rawCtx, err := LoadProjectFile(templateRoot)
	if err != nil {
		return nil, "", err
	}

	v, ok := rawCtx[specs.ProjectSpecsVersionKey]
	if !ok {
		return nil, "", nil
	}

	s, ok := v.(string)
	if !ok {
		return nil, "", fmt.Errorf("%w: got %T", specs.ErrInvalidSpecsVersion, v)
	}

	c, err := semver.NewConstraint(s)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %q: %v", specs.ErrInvalidSpecsVersion, s, err)
	}

	return c, s, nil
}

// ReservedValues reads the project file and returns the values of the recognised reserved
// configuration keys (e.g. __delimiters, __specs__version) that are present. These are the
// only __-prefixed keys allowed in a project file — CheckReservedNames rejects any others —
// and their values are made available to templates under their original key during rendering.
// Returns an empty (non-nil) map when no reserved key is present.
func ReservedValues(templateRoot string) (map[string]any, error) {
	raw, err := LoadProjectFile(templateRoot)
	if err != nil {
		return nil, err
	}

	reserved := make(map[string]any)

	for k := range specs.ReservedConfigKeys {
		if v, ok := raw[k]; ok {
			reserved[k] = v
		}
	}

	return reserved, nil
}

// ApplyComputed resolves computed definitions against the finalised context (post-prompt)
// and returns a new map containing both user inputs and computed values.
// Called after prompting and --values/--arg overrides are complete.
func ApplyComputed(ctx map[string]any, defs map[string]string, funcMap texttemplate.FuncMap, delims specs.Delimiters) (map[string]any, error) {
	if len(defs) == 0 {
		return ctx, nil
	}

	keys := make([]string, 0, len(defs))
	for k := range defs {
		keys = append(keys, k)
	}

	deps := make(map[string][]string, len(keys))
	for k, expr := range defs {
		deps[k] = extractRefs(expr, funcMap, delims)
	}

	sorted, err := topoSort(keys, deps)
	if err != nil {
		return nil, fmt.Errorf("computed values: %w", err)
	}

	result := make(map[string]any, len(ctx)+len(defs))
	maps.Copy(result, ctx)

	for _, k := range sorted {
		expr := defs[k]

		val, err := renderExpr(expr, result, funcMap, delims)
		if err != nil {
			return nil, fmt.Errorf("computed %q: %w", k, err)
		}

		result[k] = val

		slog.Debug("context key resolved", "key", k, "source", "computed")
	}

	return result, nil
}

// LoadProjectFile reads project.yaml or project.yml (falls back to project.json) and
// returns the raw, unmodified map. Reserved keys (hooks, computed, __delimiters) are
// preserved so that callers such as hooks.Load can access them directly.
// Returns ErrAmbiguousProjectFile if both YAML variants are present.
func LoadProjectFile(templateRoot string) (map[string]any, error) {
	yamlPath := filepath.Join(templateRoot, specs.ProjectYAMLFile)
	ymlPath := filepath.Join(templateRoot, specs.ProjectYMLFile)
	_, yamlErr := os.Stat(yamlPath)
	_, ymlErr := os.Stat(ymlPath)
	hasYAML := yamlErr == nil
	hasYML := ymlErr == nil

	if hasYAML && hasYML {
		return nil, specs.ErrAmbiguousProjectFile
	}

	if hasYAML || hasYML {
		chosen := yamlPath
		chosenName := specs.ProjectYAMLFile

		if hasYML {
			chosen = ymlPath
			chosenName = specs.ProjectYMLFile
		}

		data, err := os.ReadFile(chosen)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", chosenName, err)
		}

		var ctx map[string]any
		if err := yaml.Unmarshal(data, &ctx); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", chosenName, err)
		}

		return ctx, nil
	}

	jsonPath := filepath.Join(templateRoot, specs.ProjectJSONFile)

	data, err := os.ReadFile(jsonPath)
	if err != nil {
		return nil, fmt.Errorf("%w in %s", specs.ErrProjectFileMissing, templateRoot)
	}

	var ctx map[string]any
	if err := json.Unmarshal(data, &ctx); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", specs.ProjectJSONFile, err)
	}

	return ctx, nil
}

// CheckReservedNames returns ErrReservedVariableName if raw defines any variable whose
// name uses the reserved "__" prefix without being a recognised configuration key (such
// as __delimiters). Both top-level keys and computed value names are checked, since both
// become template context keys. The "__" namespace is reserved so future specs
// configuration keys can be added without clashing with existing template variables.
func CheckReservedNames(raw map[string]any) error {
	seen := make(map[string]bool)

	var offending []string

	collect := func(name string) {
		if specs.IsReservedName(name) && !seen[name] {
			seen[name] = true

			offending = append(offending, name)
		}
	}

	for k, v := range raw {
		collect(k)

		if k == "computed" {
			if m, ok := v.(map[string]any); ok {
				for ck := range m {
					collect(ck)
				}
			}
		}
	}

	if len(offending) == 0 {
		return nil
	}

	sort.Strings(offending)

	return fmt.Errorf("%w: %s", specs.ErrReservedVariableName, strings.Join(offending, ", "))
}

// extractComputed removes the "computed" key from raw and returns its string entries.
// Returns an error if any computed key conflicts with a user input key.
func extractComputed(raw map[string]any) (map[string]string, error) {
	v, ok := raw["computed"]
	if !ok {
		return nil, nil
	}

	delete(raw, "computed")

	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: \"computed\" must be a mapping, got %T", specs.ErrInvalidComputedDef, v)
	}

	defs := make(map[string]string, len(m))

	for k, val := range m {
		if _, conflict := raw[k]; conflict {
			return nil, fmt.Errorf("%w: key %q conflicts with a user input key", specs.ErrInvalidComputedDef, k)
		}

		s, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("%w: value for %q must be a string, got %T", specs.ErrInvalidComputedDef, k, val)
		}

		defs[k] = s
	}

	return defs, nil
}

// ReferencedDefaults holds the string defaults that reference other variables, as written
// in the project file, so they can be rendered again once the values they reference are final.
type ReferencedDefaults struct {
	exprs   map[string]string
	deps    map[string][]string
	order   []string // dependency order: each key after the referenced defaults it references
	funcMap texttemplate.FuncMap
	delims  specs.Delimiters
}

func newReferencedDefaults(raw map[string]any, funcMap texttemplate.FuncMap, delims specs.Delimiters) (*ReferencedDefaults, error) {
	exprs := make(map[string]string)
	keys := make([]string, 0)

	for k, v := range raw {
		if s, ok := v.(string); ok && strings.Contains(s, delims.Left) {
			exprs[k] = s
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	deps := make(map[string][]string, len(keys))
	for _, k := range keys {
		deps[k] = extractRefs(exprs[k], funcMap, delims)
	}

	order, err := topoSort(keys, deps)
	if err != nil {
		return nil, fmt.Errorf("referenced defaults: %w", err)
	}

	return &ReferencedDefaults{exprs: exprs, deps: deps, order: order, funcMap: funcMap, delims: delims}, nil
}

// Deps returns the variables the default of key references. It returns nil when key
// has no referenced default.
func (d *ReferencedDefaults) Deps(key string) []string {
	if d == nil {
		return nil
	}

	return d.deps[key]
}

// Resolve renders every referenced default whose key is not in keep against ctx, in
// dependency order, and writes the results into ctx. A kept key keeps its value in ctx,
// and the defaults referencing it are rendered from that value.
func (d *ReferencedDefaults) Resolve(ctx map[string]any, keep map[string]bool) error {
	if d == nil {
		return nil
	}

	for _, k := range d.order {
		if keep[k] {
			continue
		}

		val, err := renderExpr(d.exprs[k], ctx, d.funcMap, d.delims)
		if err != nil {
			return fmt.Errorf("referenced default %q: %w", k, err)
		}

		ctx[k] = val
	}

	return nil
}

// resolveReferencedDefaults renders string values containing the left delimiter in
// topological order against the other defaults, and returns the expressions alongside
// so the caller can render them again against the final values.
// It returns a new map; the caller's input is never modified.
func resolveReferencedDefaults(ctx map[string]any, funcMap texttemplate.FuncMap, delims specs.Delimiters) (map[string]any, *ReferencedDefaults, error) {
	defaults, err := newReferencedDefaults(ctx, funcMap, delims)
	if err != nil {
		return nil, nil, err
	}

	if len(defaults.order) == 0 {
		return ctx, defaults, nil
	}

	result := maps.Clone(ctx)
	if err := defaults.Resolve(result, nil); err != nil {
		return nil, nil, err
	}

	return result, defaults, nil
}

// topoSort returns keys in an order where each key comes after all of its
// dependencies that are also in keys. Keys may depend on external items not in
// keys; those are treated as already-resolved leaves.
// Returns an error if a cycle exists among keys.
func topoSort(keys []string, deps map[string][]string) ([]string, error) {
	inSet := make(map[string]bool, len(keys))
	for _, k := range keys {
		inSet[k] = true
	}

	inDegree := make(map[string]int, len(keys))
	dependents := make(map[string][]string, len(keys))

	for _, k := range keys {
		inDegree[k] = 0
	}

	for _, k := range keys {
		for _, dep := range deps[k] {
			if inSet[dep] {
				inDegree[k]++
				dependents[dep] = append(dependents[dep], k)
			}
		}
	}

	queue := make([]string, 0, len(keys))

	for _, k := range keys {
		if inDegree[k] == 0 {
			queue = append(queue, k)
		}
	}

	sorted := make([]string, 0, len(keys))

	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]

		sorted = append(sorted, n)

		for _, dep := range dependents[n] {
			inDegree[dep]--
			if inDegree[dep] == 0 {
				queue = append(queue, dep)
			}
		}
	}

	if len(sorted) != len(keys) {
		var cycle []string

		for _, k := range keys {
			if inDegree[k] > 0 {
				cycle = append(cycle, k)
			}
		}

		return nil, fmt.Errorf("%w: %s", specs.ErrCyclicDependency, strings.Join(cycle, ", "))
	}

	return sorted, nil
}

// extractRefs parses a delimited template expression and returns all
// top-level .Key references found in it.
// It uses texttemplate.New (not parse.New) so that Go's builtin functions
// such as eq, ne, and, or, not are registered and the parser accepts them.
func extractRefs(expr string, funcMap texttemplate.FuncMap, delims specs.Delimiters) []string {
	if !strings.Contains(expr, delims.Left) {
		return nil
	}

	tmpl, err := texttemplate.New("").
		Delims(delims.Left, delims.Right).
		Funcs(funcMap).
		Parse(expr)
	if err != nil || tmpl == nil || tmpl.Tree == nil || tmpl.Root == nil {
		slog.Debug("extractRefs: failed to parse expression; dependency detection skipped", "err", err)
		return nil // parse errors surface during actual rendering
	}

	seen := make(map[string]bool)

	var refs []string

	walkForRefs(tmpl.Root, seen, &refs)

	return refs
}

// walkForRefs recursively walks a template AST node collecting FieldNode identifiers.
func walkForRefs(node parse.Node, seen map[string]bool, refs *[]string) {
	if node == nil {
		return
	}

	switch n := node.(type) {
	case *parse.ListNode:
		for _, child := range n.Nodes {
			walkForRefs(child, seen, refs)
		}
	case *parse.ActionNode:
		walkForRefs(n.Pipe, seen, refs)
	case *parse.PipeNode:
		for _, cmd := range n.Cmds {
			walkForRefs(cmd, seen, refs)
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			walkForRefs(arg, seen, refs)
		}
	case *parse.FieldNode:
		if len(n.Ident) > 0 {
			key := n.Ident[0]
			if !seen[key] {
				seen[key] = true

				*refs = append(*refs, key)
			}
		}
	case *parse.IfNode:
		walkForRefs(n.Pipe, seen, refs)
		walkForRefs(n.List, seen, refs)

		if n.ElseList != nil {
			walkForRefs(n.ElseList, seen, refs)
		}
	case *parse.RangeNode:
		walkForRefs(n.Pipe, seen, refs)
		walkForRefs(n.List, seen, refs)

		if n.ElseList != nil {
			walkForRefs(n.ElseList, seen, refs)
		}
	case *parse.WithNode:
		walkForRefs(n.Pipe, seen, refs)
		walkForRefs(n.List, seen, refs)

		if n.ElseList != nil {
			walkForRefs(n.ElseList, seen, refs)
		}
	}
}

// renderExpr renders a single delimited template expression against ctx.
func renderExpr(expr string, ctx map[string]any, funcMap texttemplate.FuncMap, delims specs.Delimiters) (string, error) {
	tmpl, err := texttemplate.New("").
		Delims(delims.Left, delims.Right).
		Funcs(funcMap).
		Option("missingkey=error").
		Parse(expr)
	if err != nil {
		return "", err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, ctx); err != nil {
		return "", err
	}

	return buf.String(), nil
}
