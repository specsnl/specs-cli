package cmd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	gogit "github.com/go-git/go-git/v5"

	"github.com/specsnl/specs-cli/internal/specs"
	pkgtemplate "github.com/specsnl/specs-cli/internal/template"
)

// recordTemplate is the record the documentation tells template authors to use.
const recordTemplate = `{
  "template": {{ .__template.repository | toJson }},
  "commit": {{ .__template.commit | toJson }},
  "version": {{ .__template.version | toJson }},
  "values": {{ .__values | toPrettyJson }}
}
`

type record struct {
	Template string         `json:"template"`
	Commit   string         `json:"commit"`
	Version  string         `json:"version"`
	Values   map[string]any `json:"values"`
}

func readRecord(t *testing.T, target string) (rec record, raw string) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(target, "record.json"))
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("record is not valid JSON: %v\n%s", err, data)
	}

	return rec, string(data)
}

// commitRecordTemplate turns dir into a repository holding a template with the record,
// tagged 1.0.0, and returns the commit.
func commitRecordTemplate(t *testing.T, dir string) string {
	t.Helper()

	buildMinimalTemplate(t, dir, "Name: acme\n", "record.json", recordTemplate)

	repo, err := gogit.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}

	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}

	if err := wt.AddGlob("."); err != nil {
		t.Fatal(err)
	}

	hash := localCommit(t, repo, dir, "init")
	if _, err := repo.CreateTag("1.0.0", hash, nil); err != nil {
		t.Fatal(err)
	}

	return hash.String()
}

func TestValues_HoldsExactlyTheProjectVariables(t *testing.T) {
	project := `Name: acme
Private: false
UseLinear: false
Tracker: [github, linear]
Port: 1000000
Ratio: 1.5
Slug: "{{ .Name | toKebabCase }}"
Unused: later
__specs__version: ">=0.0.1"
computed:
  DbName: "{{ .Name }}_db"
hooks:
  post-use:
    - "true"
`
	src := makeValidateTemplate(t, project, map[string]string{
		"values.json": "{{ .__values | toPrettyJson }}",
		"out.txt":     "{{ .Name }}{{ if .UseLinear }}{{ .Tracker }}{{ end }}{{ .DbName }}",
	})

	valuesFile := filepath.Join(t.TempDir(), "values.json")
	if err := os.WriteFile(valuesFile, []byte(`{"Extra":"x","Name":"Big Widget"}`), 0644); err != nil {
		t.Fatal(err)
	}

	target := t.TempDir()
	if _, err := executeCmd("use", "--values", valuesFile, "--arg", "UseLinear=false", src, target); err != nil {
		t.Fatalf("use: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(target, "values.json"))
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"Name": "Big Widget", "Private": false, "UseLinear": false, "Tracker": "github",
		"Port": 1e6, "Ratio": 1.5, "Slug": "big-widget", "Unused": "later",
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("__values = %v, want %v", got, want)
	}
}

func TestValues_RenderAgainGivesTheSameProject(t *testing.T) {
	project := `Name: acme
Private: true
License: [MIT, GPL]
Port: 1000000
Ports: [1000000, 8080]
Ratio: 2.0
Slug: "{{ .Name | toKebabCase }}"
`
	src := makeValidateTemplate(t, project, map[string]string{
		"values.json":                   "{{ .__values | toPrettyJson }}",
		"{{ .__values.Slug }}/main.txt": "{{ .Name }} {{ .Private }} {{ .License }} {{ .Port }} {{ .Ports }} {{ .Ratio }}{{ if eq .Port 1000000 }} default{{ end }}",
	})

	first, second := t.TempDir(), t.TempDir()

	if _, err := executeCmd("use", "--use-defaults",
		"--arg", "Name=A & B", "--arg", "Private=false", "--arg", "License=GPL", src, first); err != nil {
		t.Fatalf("first use: %v", err)
	}

	if _, err := executeCmd("use", "--use-defaults", "--values", filepath.Join(first, "values.json"), src, second); err != nil {
		t.Fatalf("second use: %v", err)
	}

	want, got := readTree(t, first), readTree(t, second)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("second render = %v\nwant %v", got, want)
	}

	if len(want) != 2 {
		t.Errorf("rendered %d files, want 2: %v", len(want), want)
	}
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()

	files := make(map[string]string)

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(root, path)
		files[rel] = string(data)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

func TestOrigin_LocalDirectory(t *testing.T) {
	src := t.TempDir()
	commit := commitRecordTemplate(t, src)

	render := func(wantVersion string) {
		t.Helper()
		withTempRegistry(t)

		used, saved := t.TempDir(), t.TempDir()

		if _, err := executeCmd("use", "--use-defaults", src, used); err != nil {
			t.Fatalf("use: %v", err)
		}

		if err := saveAndUse(t, src, "tpl", saved, "--use-defaults"); err != nil {
			t.Fatalf("template use: %v", err)
		}

		for name, target := range map[string]string{"use": used, "template use": saved} {
			got, raw := readRecord(t, target)
			want := record{Commit: commit, Version: wantVersion, Values: map[string]any{"Name": "acme"}}

			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: record = %+v, want %+v", name, got, want)
			}

			if strings.Contains(raw, src) {
				t.Errorf("%s: record exposes the local path:\n%s", name, raw)
			}
		}
	}

	render("1.0.0")

	if err := os.WriteFile(filepath.Join(src, "init.txt"), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}

	render("1.0.0-dirty")
}

func TestOrigin_NoRepository(t *testing.T) {
	src, target := t.TempDir(), t.TempDir()
	buildMinimalTemplate(t, src, "Name: acme\n", "record.json", recordTemplate)

	if _, err := executeCmd("use", "--use-defaults", src, target); err != nil {
		t.Fatalf("use: %v", err)
	}

	got, _ := readRecord(t, target)
	if got.Template != "" || got.Commit != "" || got.Version != "" {
		t.Errorf("record = %+v, want an empty origin", got)
	}
}

// A __metadata.json that came along with the files does not describe where they came from.
func TestOrigin_UseIgnoresMetadataInTheSource(t *testing.T) {
	src, target := t.TempDir(), t.TempDir()
	buildMinimalTemplate(t, src, "Name: acme\n", "record.json", recordTemplate)

	metadata := `{"Name":"x","Repository":"https://github.com/other/repo","Commit":"abc","Version":"9.9.9",` +
		`"Created":"Mon, 01 Jan 2024 00:00:00 +0000","Updated":"Mon, 01 Jan 2024 00:00:00 +0000"}`
	if err := os.WriteFile(filepath.Join(src, specs.MetadataFile), []byte(metadata), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := executeCmd("use", "--use-defaults", src, target); err != nil {
		t.Fatalf("use: %v", err)
	}

	if got, _ := readRecord(t, target); got.Template != "" || got.Commit != "" {
		t.Errorf("record = %+v, want an empty origin", got)
	}
}

func TestOrigin_RemoteRepository(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}

	root := t.TempDir()
	commit := commitRecordTemplate(t, mkdir(t, filepath.Join(root, "owner", "repo")))

	backend := &cgi.Handler{
		Path: git,
		Args: []string{"http-backend"},
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "someone" || password != "s3cret" {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(http.StatusUnauthorized)

			return
		}

		backend.ServeHTTP(w, r)
	}))
	defer server.Close()

	withTempRegistry(t)

	publicURL := server.URL + "/owner/repo"
	source := strings.Replace(publicURL, "http://", "http://someone:s3cret@", 1)
	used, downloaded := t.TempDir(), t.TempDir()

	if _, err := executeCmd("use", "--use-defaults", source, used); err != nil {
		t.Fatalf("use: %v", err)
	}

	if _, err := executeCmd("template", "download", source, "tpl"); err != nil {
		t.Fatalf("template download: %v", err)
	}

	if _, err := executeCmd("template", "use", "--use-defaults", "tpl", downloaded); err != nil {
		t.Fatalf("template use: %v", err)
	}

	for name, target := range map[string]string{"use": used, "template use": downloaded} {
		got, raw := readRecord(t, target)
		want := record{Template: publicURL, Commit: commit, Version: "1.0.0", Values: map[string]any{"Name": "acme"}}

		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: record = %+v, want %+v", name, got, want)
		}

		if strings.Contains(raw, "s3cret") || strings.Contains(raw, "someone") {
			t.Errorf("%s: record holds the credentials:\n%s", name, raw)
		}
	}
}

func TestReservedVariables_CannotBeSet(t *testing.T) {
	for _, name := range []string{specs.TemplateValuesKey, specs.TemplateOriginKey} {
		t.Run(name, func(t *testing.T) {
			valuesFile := filepath.Join(t.TempDir(), "values.json")
			if err := os.WriteFile(valuesFile, []byte(`{"`+name+`":"x"}`), 0644); err != nil {
				t.Fatal(err)
			}

			tests := []struct {
				name    string
				project string
				args    []string
			}{
				{"project file", "Name: x\n" + name + ": x\n", nil},
				{"computed", "Name: x\ncomputed:\n  " + name + ": x\n", nil},
				{"--arg", "Name: x\n", []string{"--arg", name + "=x"}},
				{"--values", "Name: x\n", []string{"--values", valuesFile}},
			}

			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					src := t.TempDir()
					buildMinimalTemplate(t, src, tt.project, "out.txt", "{{ .Name }}")

					args := append([]string{"use", "--use-defaults"}, tt.args...)

					_, err := executeCmd(append(args, src, t.TempDir())...)
					if !errors.Is(err, specs.ErrReservedVariableName) {
						t.Errorf("error = %v, want ErrReservedVariableName", err)
					}
				})
			}
		})
	}
}

func TestReservedVariables_DoNotChangeThePrompts(t *testing.T) {
	const project = "Name: acme\nUnused: x\nUseLinear: false\nTracker: [github, linear]\n"

	contents := map[string]string{
		"without":        "{{ .Name }}{{ if .UseLinear }}{{ .Tracker }}{{ end }}",
		"record":         "{{ .Name }}{{ if .UseLinear }}{{ .Tracker }}{{ end }}" + recordTemplate,
		"field":          "{{ .Name }}{{ if .UseLinear }}{{ .Tracker }}{{ end }}{{ .__values.Unused }}",
		"as a condition": "{{ if .__values }}{{ .Name }}{{ end }}{{ if not .__template }}{{ else }}{{ if .UseLinear }}{{ .Tracker }}{{ end }}{{ end }}",
	}

	for name, content := range contents {
		t.Run(name, func(t *testing.T) {
			var passes []promptPass

			promptTemplate(t, project, content, answerPrompts(nil, &passes), nil)

			want := []promptPass{{"Name": "acme", "UseLinear": false}}
			if !reflect.DeepEqual(passes, want) {
				t.Errorf("prompt passes = %v, want %v", passes, want)
			}
		})
	}
}

func TestValidate_ReservedVariables(t *testing.T) {
	tests := []struct {
		name    string
		content string
		unknown bool
	}{
		{"known", "{{ .Name }}" + recordTemplate, false},
		{"other reserved name", "{{ .Name }}{{ .__future }}", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := t.TempDir()
			buildMinimalTemplate(t, src, "Name: acme\n", "record.json", tt.content)

			out, err := executeCmd("template", "validate", src)
			if got := strings.Contains(out, "is not defined"); got != tt.unknown {
				t.Errorf("unknown variable reported = %v, want %v\n%s", got, tt.unknown, out)
			}

			if (err != nil) != tt.unknown {
				t.Errorf("error = %v, want an error: %v", err, tt.unknown)
			}
		})
	}
}

func TestRegisteredOrigin(t *testing.T) {
	tests := []struct {
		name string
		meta *pkgtemplate.Metadata
		want pkgtemplate.Origin
	}{
		{"no metadata", nil, pkgtemplate.Origin{}},
		{
			"GitHub",
			&pkgtemplate.Metadata{Repository: "https://github.com/owner/repo", Commit: "abc", Version: "1.0.0"},
			pkgtemplate.Origin{Repository: "owner/repo", Commit: "abc", Version: "1.0.0"},
		},
		{
			"home directory",
			&pkgtemplate.Metadata{Repository: "~/templates/go", Commit: "abc", Version: "1.0.0"},
			pkgtemplate.Origin{Commit: "abc", Version: "1.0.0"},
		},
		{
			"legacy local prefix",
			&pkgtemplate.Metadata{Repository: "local:/home/me/go", Commit: "abc", Version: "1.0.0"},
			pkgtemplate.Origin{Commit: "abc", Version: "1.0.0"},
		},
		{
			"Windows path",
			&pkgtemplate.Metadata{Repository: `C:\Users\me\go`, Commit: "abc", Version: "1.0.0"},
			pkgtemplate.Origin{Commit: "abc", Version: "1.0.0"},
		},
		{
			"no commit",
			&pkgtemplate.Metadata{Repository: "https://github.com/owner/repo", Version: "1.0.0"},
			pkgtemplate.Origin{Repository: "owner/repo"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := registeredOrigin(tt.meta); got != tt.want {
				t.Errorf("registeredOrigin() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
