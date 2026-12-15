package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
)

func TestCaptureTaskBaselineReturnsComparableJSON(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	operations := []storage.TaskOperation{
		{ID: "op-b", Evidence: `{"path":"z.txt"}`},
		{ID: "op-a", Evidence: `{"path":"a.txt"}`},
		{ID: "invalid", Evidence: `{"path":"../outside.txt"}`},
		{ID: "ignored", Evidence: `{"path":"ignored.txt"}`},
	}
	baseline, digest, baselineJSON, err := captureTaskBaseline(context.Background(), workspace, []string{"op-b", "op-a", "invalid"}, operations)
	if err != nil {
		t.Fatal(err)
	}
	if baseline == nil || len(baseline.Files) != 2 || baseline.Files[0].Path != "a.txt" || baseline.Files[1].Path != "z.txt" {
		t.Fatalf("baseline = %+v", baseline)
	}
	if !baseline.CapturedAt.IsZero() {
		t.Fatalf("capturedAt = %v, want zero", baseline.CapturedAt)
	}
	var decoded plan.Baseline
	if err := json.Unmarshal([]byte(baselineJSON), &decoded); err != nil {
		t.Fatalf("baseline JSON: %v", err)
	}
	if len(decoded.Files) != 2 || decoded.Files[0].Worktree == nil || decoded.Files[0].Worktree.SHA256 == "" {
		t.Fatalf("decoded baseline = %+v", decoded)
	}
	sum := sha256.Sum256([]byte(baselineJSON))
	if digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest = %s, want %x", digest, sum)
	}
}
