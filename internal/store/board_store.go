package store

import (
	"fmt"
	"os"
	"sync"

	"github.com/BurntSushi/toml"
	"github.com/amterp/kan/internal/config"
	kanerr "github.com/amterp/kan/internal/errors"
	"github.com/amterp/kan/internal/model"
	"github.com/amterp/kan/internal/version"
)

// FileBoardStore implements BoardStore using the filesystem.
type FileBoardStore struct {
	fileAccess
	paths *config.Paths
}

// NewBoardStore creates a new board store.
func NewBoardStore(paths *config.Paths) *FileBoardStore {
	return &FileBoardStore{paths: paths}
}

// NewReadOnlyBoardStore creates a board store that reads through overlay
// (which may be nil) and refuses to write.
func NewReadOnlyBoardStore(paths *config.Paths, overlay *Overlay) *FileBoardStore {
	return &FileBoardStore{paths: paths, fileAccess: fileAccess{overlay: overlay, readOnly: true}}
}

// Create creates a new board with the given config.
func (s *FileBoardStore) Create(cfg *model.BoardConfig) error {
	if err := checkBoardName(cfg.Name); err != nil {
		return err
	}
	if err := s.checkWritable(s.paths.BoardDir(cfg.Name)); err != nil {
		return err
	}
	if s.Exists(cfg.Name) {
		return kanerr.BoardAlreadyExists(cfg.Name)
	}

	// Validate card_display config references valid custom fields
	if warnings := cfg.ValidateCardDisplay(); len(warnings) > 0 {
		return fmt.Errorf("invalid card_display config: %s", warnings[0])
	}

	cardsDir := s.paths.CardsDir(cfg.Name)

	// Create directories
	if err := os.MkdirAll(cardsDir, 0755); err != nil {
		return fmt.Errorf("failed to create board directory: %w", err)
	}

	// Write config
	if err := s.writeConfig(cfg); err != nil {
		return fmt.Errorf("failed to write board config: %w", err)
	}
	return nil
}

// Get reads the board config from disk.
// A future schema returns only its identity together with the schema error.
func (s *FileBoardStore) Get(boardName string) (*model.BoardConfig, error) {
	if err := checkBoardName(boardName); err != nil {
		return nil, err
	}
	path := s.paths.BoardConfigPath(boardName)
	data, err := s.readFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, kanerr.BoardNotFound(boardName)
		}
		return nil, fmt.Errorf("failed to read board config: %w", err)
	}

	var cfg model.BoardConfig
	var envelope struct {
		ID     string `toml:"id"`
		Name   string `toml:"name"`
		Schema string `toml:"kan_schema"`
	}
	if err := toml.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("invalid board config: %w", err)
	}
	if version.IsFutureBoardSchema(envelope.Schema) {
		return &model.BoardConfig{ID: envelope.ID, Name: envelope.Name, KanSchema: envelope.Schema}, version.InvalidBoardSchema(path, envelope.Schema)
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("invalid board config: %w", err)
	}

	// Strict version validation
	if cfg.KanSchema == "" {
		return nil, version.MissingBoardSchema(path)
	}
	if cfg.KanSchema != version.CurrentBoardSchema() {
		return nil, version.InvalidBoardSchema(path, cfg.KanSchema)
	}

	// Config problems are warnings, not errors, so a slightly wrong board still
	// loads. A command reads the same board config several times (resolving refs,
	// loading the link graph), so each warning is printed once per process.
	for _, warnings := range [][]string{
		model.ValidateLinkRules(cfg.LinkRules),
		model.ValidateColumns(cfg.Columns),
		model.ValidateReady(&cfg),
		model.ValidatePatternHooks(cfg.PatternHooks),
	} {
		for _, w := range warnings {
			warnOnce(path, w)
		}
	}

	return &cfg, nil
}

// Update writes the board config to disk.
// Note: We don't validate card_display on Update because:
// 1. The config may have been valid before stricter validation was added
// 2. Update is often just adding/removing card IDs, not changing card_display
// Validation happens on Create; invalid configs produce warnings at load time.
func (s *FileBoardStore) Update(cfg *model.BoardConfig) error {
	if err := checkBoardName(cfg.Name); err != nil {
		return err
	}
	if err := s.checkWritable(s.paths.BoardConfigPath(cfg.Name)); err != nil {
		return err
	}
	if err := s.writeConfig(cfg); err != nil {
		return fmt.Errorf("failed to update board config: %w", err)
	}
	return nil
}

// Delete removes a board and all its data (config and cards).
func (s *FileBoardStore) Delete(boardName string) error {
	if err := checkBoardName(boardName); err != nil {
		return err
	}
	if err := s.checkWritable(s.paths.BoardDir(boardName)); err != nil {
		return err
	}
	if !s.Exists(boardName) {
		return kanerr.BoardNotFound(boardName)
	}
	boardDir := s.paths.BoardDir(boardName)
	if err := os.RemoveAll(boardDir); err != nil {
		return fmt.Errorf("failed to delete board directory: %w", err)
	}
	return nil
}

// List returns the names of all boards.
func (s *FileBoardStore) List() ([]string, error) {
	boardsRoot := s.paths.BoardsRoot()

	entries, err := os.ReadDir(boardsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil // Return empty slice, not nil
		}
		return nil, fmt.Errorf("failed to read boards directory: %w", err)
	}

	var boards []string
	for _, entry := range entries {
		if entry.IsDir() {
			// Keep unreadable configs visible so callers can report the read failure.
			configPath := s.paths.BoardConfigPath(entry.Name())
			if _, err := os.Stat(configPath); os.IsNotExist(err) {
				continue
			}
			boards = append(boards, entry.Name())
		}
	}

	if boards == nil {
		boards = []string{} // Ensure non-nil
	}
	return boards, nil
}

// Exists returns true if the board exists.
func (s *FileBoardStore) Exists(boardName string) bool {
	if checkBoardName(boardName) != nil {
		return false
	}
	path := s.paths.BoardConfigPath(boardName)
	_, err := os.Stat(path)
	return err == nil
}

func (s *FileBoardStore) writeConfig(cfg *model.BoardConfig) error {
	// Stamp current schema version
	cfg.KanSchema = version.CurrentBoardSchema()

	path := s.paths.BoardConfigPath(cfg.Name)

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	return toml.NewEncoder(f).Encode(cfg)
}

func checkBoardName(boardName string) error {
	return config.CheckFileName("board name", boardName)
}

// printedWarnings records the board-config warnings already printed by this
// process, keyed by config path and message.
var printedWarnings sync.Map

func warnOnce(path, warning string) {
	if _, seen := printedWarnings.LoadOrStore(path+"\x00"+warning, true); seen {
		return
	}
	fmt.Fprintln(os.Stderr, "Warning:", warning)
}
