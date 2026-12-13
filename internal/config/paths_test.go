package config

import (
	"runtime"
	"testing"

	kanerr "github.com/amterp/kan/internal/errors"
)

func TestCheckFileName(t *testing.T) {
	for _, name := range []string{"main", "my board", "a_2n5h6dlsT", ".hidden", "v1.2", "日本語"} {
		if err := CheckFileName("board name", name); err != nil {
			t.Errorf("CheckFileName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{`..\x`, `a\b`, `foo\`} {
		if err := checkFileNameWithSep("board name", name, '\\'); !kanerr.IsValidationError(err) {
			t.Errorf("checkFileNameWithSep(%q, '\\\\') = %v, want a validation error", name, err)
		}
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{`..\x`, `a\b`, "b:c"} {
			if err := CheckFileName("board name", name); !kanerr.IsValidationError(err) {
				t.Errorf("CheckFileName(%q) = %v, want a validation error", name, err)
			}
		}
	} else if err := CheckFileName("board name", `release\west`); err != nil {
		t.Errorf("a backslash is an ordinary character here, got %v", err)
	}
	for _, name := range []string{"", ".", "..", "../x", "a/b", "/etc", "a/../b", "a\x00b"} {
		err := CheckFileName("board name", name)
		if !kanerr.IsValidationError(err) {
			t.Errorf("CheckFileName(%q) = %v, want a validation error", name, err)
		}
	}
}
