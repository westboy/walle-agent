package storage

import (
	"runtime"
	"testing"
)

func TestLatestTaskWritesExcludesInternalArtifacts(t *testing.T) {
	operations := []TaskOperation{
		{ID: "stage", ToolName: "file_write", Status: TaskOperationSucceeded, ResultRevision: 1, Evidence: `{"path":"./.walle-stage.patch","sha256":"stage"}`},
		{ID: "write-temp", ToolName: "file_write", Status: TaskOperationSucceeded, ResultRevision: 2, TargetPath: ".walle-write-123.tmp"},
		{ID: "undo-temp", ToolName: "file_write", Status: TaskOperationSucceeded, ResultRevision: 3, TargetPath: ".walle-undo-123"},
		{ID: "internal-dir", ToolName: "file_write", Status: TaskOperationSucceeded, ResultRevision: 4, TargetPath: ".walle/cache/state.json"},
		{ID: "nested-user-file", ToolName: "file_write", Status: TaskOperationSucceeded, ResultRevision: 5, TargetPath: "nested/.walle-stage.patch"},
		{ID: "delivery", ToolName: "file_write", Status: TaskOperationSucceeded, ResultRevision: 6, TargetPath: "result.txt"},
	}

	latest := LatestTaskWrites(operations)
	if _, ok := latest[".walle-stage.patch"]; ok {
		t.Fatal("internal staging patch entered latest task writes")
	}
	if _, ok := latest[".walle-write-123.tmp"]; ok {
		t.Fatal("internal write temp entered latest task writes")
	}
	if _, ok := latest[".walle-undo-123"]; ok {
		t.Fatal("internal undo temp entered latest task writes")
	}
	if _, ok := latest[".walle/cache/state.json"]; ok {
		t.Fatal("internal .walle path entered latest task writes")
	}
	if got := latest["nested/.walle-stage.patch"].ID; got != "nested-user-file" {
		t.Fatalf("nested user file = %q, want nested-user-file", got)
	}
	if got := latest["result.txt"].ID; got != "delivery" {
		t.Fatalf("delivery file = %q, want delivery", got)
	}
	if len(latest) != 2 {
		t.Fatalf("latest writes = %#v, want only user delivery paths", latest)
	}
}

func TestIsTaskInternalArtifactPath(t *testing.T) {
	windows := runtime.GOOS == "windows"
	for _, tc := range []struct {
		path string
		want bool
	}{
		{path: "", want: false},
		{path: ".walle-stage.patch", want: true},
		{path: "./.walle-stage.patch", want: true},
		{path: ".walle\\stage.patch", want: windows},
		{path: ".WALLE-STAGE.PATCH", want: windows},
		{path: ".walle-write-123.tmp", want: true},
		{path: ".walle-undo-123", want: true},
		{path: ".walle/cache/state.json", want: true},
		{path: ".walle", want: true},
		{path: "nested/.walle-stage.patch", want: false},
		{path: "nested/.walle/cache/state.json", want: false},
		{path: ".walle-stage.patch.bak", want: false},
		{path: ".walle-notes.txt", want: false},
		{path: "../.walle-stage.patch", want: false},
		{path: "/tmp/.walle-stage.patch", want: false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			if got := IsTaskInternalArtifactPath(tc.path); got != tc.want {
				t.Fatalf("IsTaskInternalArtifactPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}
