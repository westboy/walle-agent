package services

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fileTestConversationID = "file-test-conversation"

func TestFileServiceListDirectory(t *testing.T) {
	t.Run("根目录与子目录返回排序后的相对路径", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		writeFileTestFile(t, filepath.Join(workspace, "z.txt"), "z")
		writeFileTestFile(t, filepath.Join(workspace, "a.txt"), "alpha")
		writeFileTestFile(t, filepath.Join(workspace, "B.txt"), "b")
		writeFileTestFile(t, filepath.Join(workspace, "Alpha", "child.txt"), "child")
		if err := os.Mkdir(filepath.Join(workspace, "beta"), 0o755); err != nil {
			t.Fatal(err)
		}

		svc := NewFileService(workspace)
		entries, err := svc.ListDirectory(fileTestConversationID, "")
		if err != nil {
			t.Fatal(err)
		}
		assertFileEntryNames(t, entries, []string{"Alpha", "beta", "a.txt", "B.txt", "z.txt"})
		assertFileEntryPaths(t, entries, []string{"Alpha", "beta", "a.txt", "B.txt", "z.txt"})

		for _, entry := range entries {
			if _, err := time.Parse(time.RFC3339, entry.ModifiedAt); err != nil {
				t.Fatalf("ModifiedAt %q 不是 RFC3339: %v", entry.ModifiedAt, err)
			}
			switch entry.Name {
			case "Alpha", "beta":
				if !entry.IsDir {
					t.Fatalf("%s 应标记为目录", entry.Name)
				}
			case "a.txt":
				if entry.IsDir || entry.Size != int64(len("alpha")) {
					t.Fatalf("a.txt 元数据不正确: %+v", entry)
				}
			}
		}

		children, err := svc.ListDirectory(fileTestConversationID, "Alpha")
		if err != nil {
			t.Fatal(err)
		}
		assertFileEntryNames(t, children, []string{"child.txt"})
		assertFileEntryPaths(t, children, []string{"Alpha/child.txt"})
	})

	t.Run("最多返回一千项", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		for i := 0; i < 1002; i++ {
			writeFileTestFile(t, filepath.Join(workspace, fmt.Sprintf("file-%04d.txt", i)), "x")
		}

		entries, err := NewFileService(workspace).ListDirectory(fileTestConversationID, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1000 {
			t.Fatalf("expected 1000 entries, got %d", len(entries))
		}
		if entries[0].Name != "file-0000.txt" || entries[999].Name != "file-0999.txt" {
			t.Fatalf("entries were not sorted before limiting: first=%q last=%q", entries[0].Name, entries[999].Name)
		}
	})

	t.Run("拒绝父目录穿越与工作区外绝对路径", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		outside := filepath.Join(filepath.Dir(workspace), "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		svc := NewFileService(workspace)

		for _, path := range []string{"..", outside} {
			if _, err := svc.ListDirectory(fileTestConversationID, path); err == nil {
				t.Fatalf("ListDirectory(%q) 应拒绝工作区外路径", path)
			}
		}
	})

	t.Run("符号链接目录作为普通项且不允许逃逸", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		outside := filepath.Join(filepath.Dir(workspace), "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFileTestFile(t, filepath.Join(outside, "secret.txt"), "secret")
		if err := os.Symlink(outside, filepath.Join(workspace, "escape")); err != nil {
			t.Skipf("当前环境无法创建符号链接: %v", err)
		}

		svc := NewFileService(workspace)
		entries, err := svc.ListDirectory(fileTestConversationID, "")
		if err != nil {
			t.Fatal(err)
		}
		assertFileEntryNames(t, entries, []string{"escape"})
		if entries[0].IsDir {
			t.Fatal("符号链接目录不应被跟随或标记为目录")
		}
		if _, err := svc.ListDirectory(fileTestConversationID, "escape"); err == nil {
			t.Fatal("ListDirectory 应拒绝指向工作区外的符号链接")
		}
		if _, err := svc.ReadFile(fileTestConversationID, "escape/secret.txt", 1, 10); err == nil {
			t.Fatal("ReadFile 应拒绝指向工作区外的符号链接")
		}
	})
}

func TestFileServiceListDirectoryRejectsFile(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "file.txt"), "content")

	if _, err := NewFileService(workspace).ListDirectory(fileTestConversationID, "file.txt"); err == nil {
		t.Fatal("列文件路径应返回错误")
	}
}

func TestFileServiceReadFileSegments(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	content := "one\ntwo\nthree\nfour\n五"
	writeFileTestFile(t, filepath.Join(workspace, "notes.txt"), content)
	svc := NewFileService(workspace)

	tests := []struct {
		name      string
		offset    int
		limit     int
		want      string
		truncated bool
	}{
		{name: "默认偏移与分段", offset: 0, limit: 2, want: "one\ntwo", truncated: true},
		{name: "中间分段", offset: 2, limit: 2, want: "two\nthree", truncated: true},
		{name: "最后分段", offset: 4, limit: 2, want: "four\n五", truncated: false},
		{name: "偏移超出文件", offset: 99, limit: 2, want: "", truncated: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dto, err := svc.ReadFile(fileTestConversationID, "notes.txt", tt.offset, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if dto.Path != "notes.txt" {
				t.Fatalf("Path = %q, want notes.txt", dto.Path)
			}
			if dto.Content != tt.want {
				t.Fatalf("Content = %q, want %q", dto.Content, tt.want)
			}
			if dto.Truncated != tt.truncated {
				t.Fatalf("Truncated = %v, want %v", dto.Truncated, tt.truncated)
			}
			if dto.TotalSize != int64(len(content)) {
				t.Fatalf("TotalSize = %d, want %d", dto.TotalSize, len(content))
			}
		})
	}
}

func TestFileServiceReadFileLimits(t *testing.T) {
	t.Run("非正数 limit 默认五百行", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		lines := makeFileTestLines(501)
		writeFileTestFile(t, filepath.Join(workspace, "many.txt"), strings.Join(lines, "\n"))

		dto, err := NewFileService(workspace).ReadFile(fileTestConversationID, "many.txt", -1, 0)
		if err != nil {
			t.Fatal(err)
		}
		assertFileContentLines(t, dto.Content, 500)
		if !dto.Truncated {
			t.Fatal("五百行之后仍有内容，Truncated 应为 true")
		}
	})

	t.Run("超过二千行时截到二千行", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		lines := makeFileTestLines(2001)
		writeFileTestFile(t, filepath.Join(workspace, "many.txt"), strings.Join(lines, "\n"))

		dto, err := NewFileService(workspace).ReadFile(fileTestConversationID, "many.txt", 1, 5000)
		if err != nil {
			t.Fatal(err)
		}
		assertFileContentLines(t, dto.Content, 2000)
		if !dto.Truncated {
			t.Fatal("二千行之后仍有内容，Truncated 应为 true")
		}
	})
}

func TestFileServiceReadFileBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "末尾换行不产生空行", content: "a\nb\n", want: "a\nb"},
		{name: "空文件", content: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspace := newFileTestWorkspace(t)
			writeFileTestFile(t, filepath.Join(workspace, "file.txt"), tt.content)
			dto, err := NewFileService(workspace).ReadFile(fileTestConversationID, "file.txt", 1, 500)
			if err != nil {
				t.Fatal(err)
			}
			if dto.Content != tt.want || dto.Truncated {
				t.Fatalf("unexpected result: %+v", dto)
			}
			if dto.TotalSize != int64(len(tt.content)) {
				t.Fatalf("TotalSize = %d, want %d", dto.TotalSize, len(tt.content))
			}
		})
	}
}

func TestFileServiceReadFileRejectsInvalidInput(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "binary.bin"), "text\x00more")
	writeFileTestFile(t, filepath.Join(workspace, "file.txt"), "content")
	if err := os.Mkdir(filepath.Join(workspace, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(filepath.Dir(workspace), "outside.txt")
	writeFileTestFile(t, outsideFile, "outside")
	svc := NewFileService(workspace)

	t.Run("拒绝二进制文件", func(t *testing.T) {
		if _, err := svc.ReadFile(fileTestConversationID, "binary.bin", 1, 10); err == nil {
			t.Fatal("二进制文件应返回错误")
		}
	})

	t.Run("不存在路径保留错误链", func(t *testing.T) {
		if _, err := svc.ReadFile(fileTestConversationID, "missing.txt", 1, 10); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ReadFile 不存在路径错误 = %v, want os.ErrNotExist", err)
		}
		if _, err := svc.ListDirectory(fileTestConversationID, "missing"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ListDirectory 不存在路径错误 = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("目录不能作为文件读取", func(t *testing.T) {
		if _, err := svc.ReadFile(fileTestConversationID, "dir", 1, 10); err == nil {
			t.Fatal("读取目录应返回错误")
		}
	})

	t.Run("拒绝父目录穿越与工作区外绝对路径", func(t *testing.T) {
		for _, path := range []string{"../outside.txt", outsideFile} {
			if _, err := svc.ReadFile(fileTestConversationID, path, 1, 10); err == nil {
				t.Fatalf("ReadFile(%q) 应拒绝工作区外路径", path)
			}
		}
	})
}

func TestFileServiceSearchFiles(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "README.md"), "readme")
	writeFileTestFile(t, filepath.Join(workspace, "docs", "guide.md"), "guide")
	writeFileTestFile(t, filepath.Join(workspace, "docs", "notes.txt"), "notes")
	writeFileTestFile(t, filepath.Join(workspace, "node_modules", "pkg", "index.js"), "ignored")
	writeFileTestFile(t, filepath.Join(workspace, ".git", "config"), "ignored")

	svc := NewFileService(workspace)
	entries, err := svc.SearchFiles(fileTestConversationID, "readme")
	if err != nil {
		t.Fatal(err)
	}
	assertFileEntryPaths(t, entries, []string{"README.md"})

	entries, err = svc.SearchFiles(fileTestConversationID, "docs")
	if err != nil {
		t.Fatal(err)
	}
	assertFileEntryPaths(t, entries, []string{"docs/guide.md", "docs/notes.txt"})

	for _, query := range []string{"node_modules", ".git", ""} {
		entries, err = svc.SearchFiles(fileTestConversationID, query)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("query %q should not return ignored or empty results: %+v", query, entries)
		}
	}
}

func TestFileServiceSearchFilesLimitsResults(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	for i := 0; i < 60; i++ {
		writeFileTestFile(t, filepath.Join(workspace, fmt.Sprintf("match-%02d.txt", i)), "x")
	}

	entries, err := NewFileService(workspace).SearchFiles(fileTestConversationID, "match")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 50 {
		t.Fatalf("expected 50 results, got %d", len(entries))
	}
}

func newFileTestWorkspace(t *testing.T) string {
	t.Helper()
	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	return workspace
}

func writeFileTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeFileTestLines(count int) []string {
	lines := make([]string, count)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%04d", i+1)
	}
	return lines
}

func assertFileEntryNames(t *testing.T, entries []FileEntryDTO, want []string) {
	t.Helper()
	if len(entries) != len(want) {
		t.Fatalf("entry count = %d, want %d", len(entries), len(want))
	}
	for i := range want {
		if entries[i].Name != want[i] {
			t.Fatalf("entry %d name = %q, want %q", i, entries[i].Name, want[i])
		}
	}
}

func assertFileEntryPaths(t *testing.T, entries []FileEntryDTO, want []string) {
	t.Helper()
	for i := range want {
		if entries[i].Path != want[i] {
			t.Fatalf("entry %d path = %q, want %q", i, entries[i].Path, want[i])
		}
	}
}

func assertFileContentLines(t *testing.T, content string, want int) {
	t.Helper()
	got := 1
	if content == "" {
		got = 0
	}
	got += strings.Count(content, "\n")
	if got != want {
		t.Fatalf("content line count = %d, want %d", got, want)
	}
}
