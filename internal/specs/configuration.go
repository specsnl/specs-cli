package specs

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/adrg/xdg"
)

const (
	AppName         = "specs"
	TemplateDirName = "templates"

	// HookEnvPrefix is the default prefix for context env vars injected into hooks.
	HookEnvPrefix = "SPECS_"

	// File names inside a template root
	ProjectYAMLFile = "project.yaml"
	ProjectYMLFile  = "project.yml"
	ProjectJSONFile = "project.json" // backward-compat fallback
	MetadataFile    = "__metadata.json"
	StatusFile      = "__status.json"
	VerbatimFile    = ".specsverbatim"
	TemplateDirFile = "template" // the subdirectory that gets rendered

	// ProjectDelimitersKey is the reserved project.yaml key that overrides the default
	// template delimiters. Its value must be a mapping with non-empty "left" and "right"
	// string fields. Example:
	//
	//	__delimiters:
	//	  left: "[["
	//	  right: "]]"
	ProjectDelimitersKey = "__delimiters"

	// ProjectSpecsVersionKey is the reserved project.yaml key that declares a semver
	// constraint on the specs CLI version required to use the template. Its value must
	// be a valid Masterminds/semver constraint string (both lower and upper bounds are
	// supported). The key is consumed during template load and never exposed as a
	// template variable. Example:
	//
	//	__specs__version: ^0.1.0
	ProjectSpecsVersionKey = "__specs__version"

	// TemplateValuesKey and TemplateOriginKey are the read-only variables specs adds
	// when it renders template/. No project file, --values or --arg may set them, so
	// they are not in ReservedConfigKeys.
	TemplateValuesKey = "__values"
	TemplateOriginKey = "__template"

	// ReservedKeyPrefix marks project.yaml keys that carry specs configuration rather
	// than user variables. The whole namespace is reserved so future configuration keys
	// can be added without clashing with existing template variables; templates may not
	// define variables (or computed values) with this prefix.
	ReservedKeyPrefix = "__"
)

// ReservedConfigKeys is the set of recognised __-prefixed keys that carry configuration.
// Any other __-prefixed key in a project file is rejected via ErrReservedVariableName.
var ReservedConfigKeys = map[string]bool{
	ProjectDelimitersKey:   true,
	ProjectSpecsVersionKey: true,
}

// IsReservedName reports whether name uses the reserved __ prefix without being a
// recognised configuration key. Such names may not be used as template variables.
func IsReservedName(name string) bool {
	return strings.HasPrefix(name, ReservedKeyPrefix) && !ReservedConfigKeys[name]
}

// ConfigDir returns the specs configuration directory.
// Defaults to $XDG_CONFIG_HOME/specs (~/.config/specs).
func ConfigDir() string {
	return filepath.Join(xdg.ConfigHome, AppName)
}

// TemplateDir returns the directory where registered templates are stored.
func TemplateDir() string {
	return filepath.Join(ConfigDir(), TemplateDirName)
}

// TemplatePath returns the full path to a specific registered template by name.
func TemplatePath(name string) string {
	return filepath.Join(TemplateDir(), name)
}

// IsRegistryInitialised reports whether the template directory exists on disk.
func IsRegistryInitialised() bool {
	info, err := os.Stat(TemplateDir())
	return err == nil && info.IsDir()
}

// EnsureRegistry creates the template registry directory if it does not already exist.
func EnsureRegistry() error {
	return os.MkdirAll(TemplateDir(), 0755)
}
