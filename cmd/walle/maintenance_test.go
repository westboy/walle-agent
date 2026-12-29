package main

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestTransientCheckpointRoundTripAndReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "maintenance", "transient-events.json")
	first := transientCheckpoint{
		Version: transientCheckpointVersion, SelectionHash: "selection", InitialEvents: 10,
		MaxRowID: 20, TotalRuns: 2, EligibleRuns: 1, ProtectedRuns: 1,
		TotalEvents: 10, EligibleEvents: 6, ProtectedEvents: 4,
		EligibleRunIDs: []string{"run-eligible"}, ProtectedRunIDs: []string{"run-protected"},
		LastRowID: 5, Deleted: 2, UpdatedAt: time.Now().UTC(),
	}
	if err := saveTransientCheckpoint(path, first); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadTransientCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, first) {
		t.Fatalf("checkpoint = %+v, want %+v", loaded, first)
	}
	first.Deleted = 3
	first.LastRowID = 8
	if err := saveTransientCheckpoint(path, first); err != nil {
		t.Fatal(err)
	}
	loaded, err = loadTransientCheckpoint(path)
	if err != nil || loaded.Deleted != 3 || loaded.LastRowID != 8 {
		t.Fatalf("replaced checkpoint = %+v, err=%v", loaded, err)
	}
}
