//go:build windows

package workspace

import (
	"strings"
	"testing"
)

func TestCanonicalizeDirectoryWindowsCaseKey(t *testing.T) {
	dir := t.TempDir()
	_, lower, err := CanonicalizeDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, upper, err := CanonicalizeDirectory(strings.ToUpper(dir))
	if err != nil {
		t.Fatal(err)
	}
	if lower != upper {
		t.Fatalf("Windows case variants produced keys %q and %q", lower, upper)
	}
}
