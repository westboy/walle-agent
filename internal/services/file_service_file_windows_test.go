//go:build windows

package services

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileServiceOpenAndRevealHoldSourceHandle(t *testing.T) {
	for _, test := range []struct {
		name string
		file string
		call func(*FileService) error
	}{
		{
			name: "打开期间持有源文件句柄",
			file: "report.docx",
			call: func(service *FileService) error {
				return service.OpenWorkspaceFile(fileTestConversationID, "report.docx")
			},
		},
		{
			name: "定位期间持有源文件句柄",
			file: "script.ps1",
			call: func(service *FileService) error {
				return service.RevealWorkspaceFile(fileTestConversationID, "script.ps1")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			workspace := newFileTestWorkspace(t)
			source := filepath.Join(workspace, test.file)
			writeFileTestFile(t, source, "content")
			service := NewFileService(workspace)
			hold := func(string, string) error {
				if err := os.Rename(source, source+".moved"); err == nil {
					_ = os.Rename(source+".moved", source)
					t.Fatal("source was renamed while the service-held handle was open")
				}
				return nil
			}
			service.openFileDefaultApp = hold
			service.revealFile = hold

			if err := test.call(service); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(source, source+".moved"); err != nil {
				t.Fatalf("source handle was not released after request: %v", err)
			}
		})
	}
}
