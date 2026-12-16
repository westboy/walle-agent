package services

import (
	"errors"
	"path/filepath"
	"testing"

	"walle-agent/internal/workspace"
)

func TestFileServiceReadFileAssetUsesAuthorizedAdditionalRoot(t *testing.T) {
	projects, files, conversation, _, additional := newWorkspaceRootServiceFixture(t)
	writeFileTestFile(t, filepath.Join(additional, "nested", "shared.svg"), `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	root, err := projects.AddWorkspaceRoot(conversation.ID, additional)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := files.ReadFileAssetAtRoot(conversation.ID, root.ID, "nested/shared.svg")
	if err != nil || asset.ContentType != "image/svg+xml" || asset.RootID != root.ID {
		t.Fatalf("additional asset read = %+v, %v", asset, err)
	}
	if err := projects.RevokeWorkspaceRoot(conversation.ID, root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := files.ReadFileAssetAtRoot(conversation.ID, root.ID, "nested/shared.svg"); !errors.Is(err, workspace.ErrWorkspaceRootRevoked) {
		t.Fatalf("revoked asset read error = %v", err)
	}
}
