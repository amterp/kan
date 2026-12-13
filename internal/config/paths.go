package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	kanerr "github.com/amterp/kan/internal/errors"
)

const (
	DefaultKanDir     = ".kan"
	BoardsDir         = "boards"
	CardsDir          = "cards"
	ConfigFileName    = "config.toml"
	GlobalConfigDir   = ".config/kan"
	CustomFaviconFile = "favicon.svg"
)

// CheckFileName returns a validation error unless name can be one file or
// directory name. Board names and card IDs become path elements under the Kan
// root, so one holding a separator or ".." would name a file outside its
// directory. field names the input in the error, such as "board name".
//
// A backslash is refused only on Windows, where it is a path separator.
// Elsewhere it is an ordinary character that existing boards may use.
func CheckFileName(field, name string) error {
	return checkFileNameWithSep(field, name, os.PathSeparator)
}

func checkFileNameWithSep(field, name string, sep rune) error {
	if name == "" || name == "." || strings.ContainsAny(name, "/\x00") ||
		(sep != '/' && strings.ContainsRune(name, sep)) || !filepath.IsLocal(name) {
		return kanerr.InvalidField(field, fmt.Sprintf("%q cannot be used as a file name", name))
	}
	return nil
}

// Paths provides path resolution for Kan data files.
type Paths struct {
	projectRoot  string
	dataLocation string // Custom location from config, empty for default
}

// NewPaths creates a new Paths resolver for the given project.
func NewPaths(projectRoot string, dataLocation string) *Paths {
	return &Paths{
		projectRoot:  projectRoot,
		dataLocation: dataLocation,
	}
}

// ProjectRoot returns the project root directory. Pattern hooks run with this as
// their working directory, so relative hook commands must be resolved against it.
func (p *Paths) ProjectRoot() string {
	return p.projectRoot
}

// DataLocation returns the custom data location, or "" for the default.
func (p *Paths) DataLocation() string {
	return p.dataLocation
}

// KanRoot returns the root directory for Kan data.
func (p *Paths) KanRoot() string {
	if p.dataLocation != "" {
		return filepath.Join(p.projectRoot, p.dataLocation)
	}
	return filepath.Join(p.projectRoot, DefaultKanDir)
}

// BoardsRoot returns the boards directory.
func (p *Paths) BoardsRoot() string {
	return filepath.Join(p.KanRoot(), BoardsDir)
}

// BoardDir returns the directory for a specific board.
func (p *Paths) BoardDir(boardName string) string {
	return filepath.Join(p.BoardsRoot(), boardName)
}

// BoardConfigPath returns the config file path for a board.
func (p *Paths) BoardConfigPath(boardName string) string {
	return filepath.Join(p.BoardDir(boardName), ConfigFileName)
}

// CardsDir returns the cards directory for a board.
func (p *Paths) CardsDir(boardName string) string {
	return filepath.Join(p.BoardDir(boardName), CardsDir)
}

// CardPath returns the file path for a specific card.
func (p *Paths) CardPath(boardName, cardID string) string {
	return filepath.Join(p.CardsDir(boardName), cardID+".json")
}

// ProjectConfigPath returns the path to the project config file.
func (p *Paths) ProjectConfigPath() string {
	return filepath.Join(p.KanRoot(), ConfigFileName)
}

// CustomFaviconPath returns the path to a custom favicon file.
func (p *Paths) CustomFaviconPath() string {
	return filepath.Join(p.KanRoot(), CustomFaviconFile)
}

// GlobalConfigPath returns the path to the global config file.
func GlobalConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, GlobalConfigDir, ConfigFileName)
}

// GlobalConfigDir returns the directory for global config.
func GlobalConfigDirPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, GlobalConfigDir)
}
