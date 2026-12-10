package tools

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestManagedCommandStopsDescendants(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		child := "@echo off\r\ntimeout /t 2 /nobreak >nul\r\necho late>late.txt\r\n"
		if err := os.WriteFile(filepath.Join(dir, "child.cmd"), []byte(child), 0o644); err != nil {
			t.Fatal(err)
		}
		parent := "@echo off\r\necho ready>ready.txt\r\nstart \"\" /b cmd.exe /c child.cmd\r\ntimeout /t 10 /nobreak >nul\r\n"
		script := filepath.Join(dir, "parent.cmd")
		if err := os.WriteFile(script, []byte(parent), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd = NewManagedCommand(ctx, "cmd", "/c", script)
	} else {
		cmd = NewManagedCommand(ctx, "sh", "-c", "printf ready > ready.txt; (sleep 2; printf late > late.txt) & wait")
	}
	cmd.Dir = dir
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	waitForManagedProcessMarker(t, filepath.Join(dir, "ready.txt"), &output)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled command must not report success")
		}
		t.Logf("managed wait result: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("managed command did not stop after cancellation")
	}
	time.Sleep(2100 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("descendant survived process-tree cancellation: %v", err)
	}
}

func TestManagedCommandPreservesExitError(t *testing.T) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = NewManagedCommand(context.Background(), "cmd", "/c", "exit 7")
	} else {
		cmd = NewManagedCommand(context.Background(), "sh", "-c", "exit 7")
	}
	var exitErr *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("managed command exit result = %v", err)
	}
}

func waitForManagedProcessMarker(t *testing.T, path string, output *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected managed descendant to start: %s", output.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
