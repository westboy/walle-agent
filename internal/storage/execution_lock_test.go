package storage

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecutionLockReleaseAllowsReacquire(t *testing.T) {
	dir := t.TempDir()
	lock, err := AcquireExecutionLock(dir)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := AcquireExecutionLock(dir); !errors.Is(err, ErrDataDirBusy) {
		t.Fatalf("second acquire error = %v, want ErrDataDirBusy", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	lock, err = AcquireExecutionLock(dir)
	if err != nil {
		t.Fatalf("reacquire: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("release again: %v", err)
	}
}

func TestExecutionLockAllowsDifferentDataDirs(t *testing.T) {
	first, err := AcquireExecutionLock(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := AcquireExecutionLock(t.TempDir())
	if err != nil {
		t.Fatalf("acquire independent data dir: %v", err)
	}
	if err := second.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestDataDirCanonicalizesAlias(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(realDir, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Setenv("WALLE_DATA_DIR", alias)
	got, err := DataDir()
	if err != nil {
		t.Fatalf("DataDir: %v", err)
	}
	want, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("DataDir = %q, want %q", got, want)
	}
}

func TestOpenCloseReleasesExecutionLock(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := Open(); !errors.Is(err, ErrDataDirBusy) {
		t.Fatalf("second open error = %v, want ErrDataDirBusy", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	db, err = Open()
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close again: %v", err)
	}
}

func TestOpenFailureReleasesExecutionLock(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "walle.db"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALLE_DATA_DIR", dir)
	if _, err := Open(); err == nil {
		t.Fatal("Open with invalid database path should fail")
	}
	if err := os.Remove(filepath.Join(dir, "walle.db")); err != nil {
		t.Fatal(err)
	}
	db, err := Open()
	if err != nil {
		t.Fatalf("open after failure: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionLockProcessContention(t *testing.T) {
	dir := t.TempDir()
	lock, err := AcquireExecutionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	output, exitCode := runLockHelper(t, "acquire", dir, "")
	if exitCode != 3 || !strings.Contains(output, "busy") {
		t.Fatalf("helper while locked: code=%d output=%q", exitCode, output)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	output, exitCode = runLockHelper(t, "acquire", dir, "")
	if exitCode != 0 || !strings.Contains(output, "acquired") {
		t.Fatalf("helper after release: code=%d output=%q", exitCode, output)
	}
}

func TestExecutionLockHolderExitReleases(t *testing.T) {
	dir := t.TempDir()
	cmd := newLockHelper("hold", dir, "")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	if readErr != nil || strings.TrimSpace(line) != "locked" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("holder output=%q err=%v stderr=%q", line, readErr, stderr.String())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	lock, err := AcquireExecutionLock(dir)
	if err != nil {
		t.Fatalf("acquire after holder exit: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestLockContenderDoesNotMigrateOrRecover(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	conv := &Conversation{Title: "竞争恢复", ModelID: "p::m"}
	if err := NewConversationRepo(db).Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	message := &Message{ConversationID: conv.ID, Role: RoleAssistant, Status: StatusStreaming, RunID: "run-contender"}
	if err := NewMessageRepo(db).Create(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	task := &Task{Type: TaskBackground, Status: TaskRunning, ConversationID: conv.ID, RunID: message.RunID, Prompt: "竞争任务"}
	if err := NewTaskRepo(db).Create(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	goal := &Goal{ConversationID: conv.ID, Objective: "竞争目标", Status: GoalActive, ProgressJSON: `{"turn":1}`}
	if err := NewGoalRepo(db).Create(context.Background(), goal); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	lock, err := AcquireExecutionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	output, exitCode := runLockHelper(t, "open-db", dir, "")
	if exitCode != 3 || !strings.Contains(output, "busy") {
		t.Fatalf("contender open: code=%d output=%q", exitCode, output)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}

	db, err = Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	gotMessage, err := NewMessageRepo(db).Get(context.Background(), message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotMessage.Status != StatusStreaming {
		t.Fatalf("contender changed message status to %q", gotMessage.Status)
	}
	gotTask, err := NewTaskRepo(db).Get(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != TaskRunning {
		t.Fatalf("contender changed task status to %q", gotTask.Status)
	}
	gotGoal, err := NewGoalRepo(db).Get(context.Background(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotGoal.Status != GoalActive {
		t.Fatalf("contender changed goal status to %q", gotGoal.Status)
	}
}

func runLockHelper(t *testing.T, mode, dir, extra string) (string, int) {
	t.Helper()
	cmd := newLockHelper(mode, dir, extra)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return string(output), 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return string(output), exitErr.ExitCode()
	}
	t.Fatalf("start helper: %v", err)
	return "", -1
}

func TestExecutionLockNotInheritedByChild(t *testing.T) {
	dir := t.TempDir()
	markerDir := t.TempDir()
	readyPath := filepath.Join(markerDir, "ready")
	releasePath := filepath.Join(markerDir, "release")
	resultPath := filepath.Join(markerDir, "result")
	extra := strings.Join([]string{readyPath, releasePath, resultPath}, "\n")

	cmd := newLockHelper("hold-child", dir, extra)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	if readErr != nil || strings.TrimSpace(line) != "locked" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("holder output=%q err=%v stderr=%q", line, readErr, stderr.String())
	}
	waitForFile(t, readyPath)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(releasePath, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if got := strings.TrimSpace(string(waitForFile(t, resultPath))); got != "acquired" {
		t.Fatalf("child result = %q, want acquired", got)
	}
}

func newLockHelper(mode, dir, extra string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestExecutionLockHelperProcess$")
	cmd.Env = lockHelperEnv(mode, dir, extra)
	return cmd
}

func lockHelperEnv(mode, dir, extra string) []string {
	env := make([]string, 0, len(os.Environ())+3)
	for _, item := range os.Environ() {
		if strings.HasPrefix(item, "WALLE_LOCK_") {
			continue
		}
		env = append(env, item)
	}
	return append(env, "WALLE_LOCK_HELPER="+mode, "WALLE_LOCK_DIR="+dir, "WALLE_LOCK_EXTRA="+extra, "WALLE_DATA_DIR="+dir)
}

func waitForFile(t *testing.T, path string) []byte {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			return data
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
	return nil
}

func TestExecutionLockHelperProcess(t *testing.T) {
	mode := os.Getenv("WALLE_LOCK_HELPER")
	if mode == "" {
		return
	}
	dir := os.Getenv("WALLE_LOCK_DIR")
	extra := os.Getenv("WALLE_LOCK_EXTRA")
	if mode == "open-db" {
		db, err := Open()
		if errors.Is(err, ErrDataDirBusy) {
			fmt.Println("busy")
			os.Exit(3)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		_ = db.Close()
		fmt.Println("opened")
		os.Exit(0)
	}
	if mode == "hold-child" {
		lock, err := AcquireExecutionLock(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer lock.Release()
		child := newLockHelper("wait-acquire", dir, extra)
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println("locked")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}

	lock, err := AcquireExecutionLock(dir)
	if mode == "acquire" {
		if errors.Is(err, ErrDataDirBusy) {
			fmt.Println("busy")
			os.Exit(3)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		_ = lock.Release()
		fmt.Println("acquired")
		os.Exit(0)
	}
	if mode == "hold" {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer lock.Release()
		fmt.Println("locked")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	if mode == "wait-acquire" {
		paths := strings.Split(extra, "\n")
		if len(paths) != 3 {
			fmt.Fprintln(os.Stderr, "invalid helper paths")
			os.Exit(2)
		}
		if err := os.WriteFile(paths[0], []byte("ready"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(paths[1]); err == nil {
				break
			}
			if time.Now().After(deadline) {
				fmt.Fprintln(os.Stderr, "release timeout")
				os.Exit(2)
			}
			time.Sleep(20 * time.Millisecond)
		}
		deadline = time.Now().Add(5 * time.Second)
		for {
			lock, err = AcquireExecutionLock(dir)
			if !errors.Is(err, ErrDataDirBusy) {
				break
			}
			if time.Now().After(deadline) {
				_ = os.WriteFile(paths[2], []byte("busy"), 0o600)
				os.Exit(0)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			_ = os.WriteFile(paths[2], []byte("error: "+err.Error()), 0o600)
			os.Exit(0)
		}
		_ = lock.Release()
		_ = os.WriteFile(paths[2], []byte("acquired"), 0o600)
		os.Exit(0)
	}
	fmt.Fprintf(os.Stderr, "unknown helper mode %q", mode)
	os.Exit(2)
}
