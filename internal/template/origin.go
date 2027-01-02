package template

// Origin is where a template comes from, as templates read it from __template.
// A field that is not known is empty.
type Origin struct {
	// Repository ends up in the generated project: never set it to a local path or
	// to a URL with credentials.
	Repository string
	Commit     string
	Version    string
}

func (o Origin) values() map[string]any {
	return map[string]any{
		"repository": o.Repository,
		"commit":     o.Commit,
		"version":    o.Version,
	}
}
