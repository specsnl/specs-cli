package cmd

import (
	"github.com/specsnl/specs-cli/internal/host"
	pkgtemplate "github.com/specsnl/specs-cli/internal/template"
	pkggit "github.com/specsnl/specs-cli/internal/util/git"
)

// registeredOrigin returns the origin recorded in a registered template's metadata.
func registeredOrigin(meta *pkgtemplate.Metadata) pkgtemplate.Origin {
	if meta == nil {
		return pkgtemplate.Origin{}
	}

	// A stored local path either parses as a local source or not at all.
	var repository string
	if src, err := host.Parse(meta.Repository); err == nil {
		repository = src.PublicName()
	}

	return newOrigin(repository, meta.Commit, meta.Version)
}

// sourceOrigin returns the origin of src, whose files are in dir.
func sourceOrigin(src *host.Source, dir string) *pkgtemplate.Origin {
	desc, _ := pkggit.Describe(dir) // not a repository: no commit to report
	origin := newOrigin(src.PublicName(), desc.Commit, desc.Version)

	return &origin
}

func newOrigin(repository, commit, version string) pkgtemplate.Origin {
	if commit == "" {
		version = ""
	}

	return pkgtemplate.Origin{Repository: repository, Commit: commit, Version: version}
}
