//go:build windows

package storage

import (
	"errors"
	"strings"
	"testing"
)

func TestExecutionLockWindowsCaseAlias(t *testing.T) {
	dir := t.TempDir()
	lock, err := AcquireExecutionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, err := AcquireExecutionLock(strings.ToUpper(dir)); !errors.Is(err, ErrDataDirBusy) {
		t.Fatalf("case alias acquire error = %v, want ErrDataDirBusy", err)
	}
}
