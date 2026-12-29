package app

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/services"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestLogOutputFormats(t *testing.T) {
	for _, format := range []string{"", "text", " JSON ", "invalid"} {
		t.Run("format="+format, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("WALLE_LOG_LEVEL", "debug")
			t.Setenv("WALLE_LOG_FILE", "1")
			t.Setenv("WALLE_LOG_FORMAT", format)
			var stderr bytes.Buffer
			logs := newAppLogs(dir, &stderr)
			defer logs.close()
			const id = "run-74fe5218-cb18-417e-8fdb-9ff60f8d1d52"
			logger := logs.logger.Named("agent").With(zap.String("run_id", id), zap.String("conversation_id", "other-id"), zap.String("message_id", "msg-id"))
			logger.Info("run.started", zap.String("model", "custom"))
			logger.Error("run.failed", zap.Int("http_status", 422), zap.String("observed_at", "adk.event"),
				zap.String("error", "stream read failed: unexpected EOF"),
				zap.String("error_type", "*compose.internalError"), zap.Strings("error_chain", []string{"*compose.internalError", "*openai.APIError"}),
				zap.Strings("stack", []string{"agent.consume run_stream.go:176", "agent.runADK engine.go:1320"}))
			logs.close()
			console := stderr.String()
			for _, want := range []string{"INFO", "ERROR", "[agent]", "logging_test.go:", "run=74fe5218", "http_status=422", "observed_at=adk.event", "error=", "unexpected EOF", "*openai.APIError", "\n    at agent.consume run_stream.go:176\n    at agent.runADK engine.go:1320"} {
				if !strings.Contains(console, want) {
					t.Errorf("missing %q in %s", want, console)
				}
			}
			for _, unwanted := range []string{"{", "schema_version", "other-id", "msg-id", id, "error_type=", "\x1b["} {
				if strings.Contains(console, unwanted) {
					t.Errorf("unexpected %q in %s", unwanted, console)
				}
			}
			if format == "invalid" && strings.Count(console, "log.invalid_format") != 1 {
				t.Fatal(console)
			}
			file, err := os.ReadFile(filepath.Join(dir, logDirectory, activeLog))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(file, []byte("\x1b[")) {
				t.Fatal("color codes written to file")
			}
			if format == " JSON " {
				lines := bytes.Split(bytes.TrimSpace(file), []byte("\n"))
				if len(lines) != 2 || !json.Valid(lines[0]) || !json.Valid(lines[1]) ||
					!bytes.Contains(lines[1], []byte(`"schema_version":1`)) || !bytes.Contains(lines[1], []byte(id)) {
					t.Fatal(string(file))
				}
				return
			}
			for _, want := range []string{"run_id=" + id, "conversation_id=other-id", "message_id=msg-id", "run.failed", "error=", "unexpected EOF", "\n    at agent.consume"} {
				if !bytes.Contains(file, []byte(want)) {
					t.Errorf("missing %q in %s", want, file)
				}
			}
			if bytes.ContainsAny(file, "{}") {
				t.Fatal("text format contains JSON field blocks")
			}
		})
	}
}

func TestDefaultLogLevelIsDebug(t *testing.T) {
	t.Setenv("WALLE_LOG_LEVEL", "")
	t.Setenv("WALLE_LOG_FILE", "0")
	var stderr bytes.Buffer
	logs := newAppLogs(t.TempDir(), &stderr)
	defer logs.close()
	if logs.level.String() != "debug" {
		t.Fatalf("default level = %s", logs.level.String())
	}
	logs.logger.Debug("test.default_debug")
	if !strings.Contains(stderr.String(), "test.default_debug") {
		t.Fatalf("default DEBUG output missing: %s", stderr.String())
	}
}

func TestInvalidLogLevelFallsBackToInfo(t *testing.T) {
	t.Setenv("WALLE_LOG_LEVEL", "invalid")
	t.Setenv("WALLE_LOG_FILE", "0")
	var stderr bytes.Buffer
	logs := newAppLogs(t.TempDir(), &stderr)
	defer logs.close()
	if logs.level.String() != "info" || strings.Count(stderr.String(), "log.invalid_level") != 1 {
		t.Fatalf("invalid level fallback = %s, output = %s", logs.level.String(), stderr.String())
	}
}

func TestConsoleColorAndContextIsolation(t *testing.T) {
	var out bytes.Buffer
	level := zap.NewAtomicLevelAt(zap.InfoLevel)
	root := zap.New(newTextCore(zapcore.AddSync(&out), level, true, true))
	first := root.With(zap.String("run_id", "run-aaaaaaaa-1111"))
	second := root.With(zap.String("run_id", "run-bbbbbbbb-2222"))
	first.Info("run.started", zap.String("model", "custom\nname"))
	level.SetLevel(zap.DebugLevel)
	second.Debug("model.attempt", zap.String("request_id", "12345678-0000"))
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 || strings.Contains(lines[0], "\x1b[") || !strings.Contains(lines[0], "开始执行 run=aaaaaaaa") ||
		!strings.Contains(lines[1], "\x1b[") || !strings.Contains(lines[1], "run=bbbbbbbb request=12345678") ||
		strings.Contains(lines[1], "aaaaaaaa") {
		t.Fatal(out.String())
	}
}

func TestLogFormatSwitchRotatesOnce(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WALLE_LOG_LEVEL", "info")
	t.Setenv("WALLE_LOG_FILE", "1")
	for _, format := range []string{"json", "json", "text", "text", "json"} {
		t.Setenv("WALLE_LOG_FORMAT", format)
		logs := newAppLogs(dir, io.Discard)
		logs.logger.Info("app.started")
		logs.close()
	}
	archives, err := filepath.Glob(filepath.Join(dir, logDirectory, "*.gz"))
	if err != nil || len(archives) != 2 {
		t.Fatalf("archives %v %v", archives, err)
	}
	for i, path := range archives {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		b, err := io.ReadAll(gz)
		if err != nil {
			t.Fatal(err)
		}
		lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
		if len(lines) != 2 || json.Valid(lines[0]) != (i == 0) || json.Valid(lines[1]) != (i == 0) {
			t.Fatalf("mixed formats: %s", b)
		}
	}
}

func TestSessionLogLevelControlsOnlyThisAppAndBothOutputs(t *testing.T) {
	t.Setenv("WALLE_LOG_LEVEL", "info")
	t.Setenv("WALLE_LOG_FILE", "1")
	dir := t.TempDir()
	var stderr, other bytes.Buffer
	logs := newAppLogs(dir, &stderr)
	defer logs.close()
	second := newAppLogs(t.TempDir(), &other)
	defer second.close()
	manager := lifecycle.New()
	service := services.NewTrajectoryService(nil, logs.level, filepath.Join(dir, logDirectory), manager)
	child := logs.logger.Named("agent")
	child.Debug("test.before")
	if service.GetLogLevel() != "info" {
		t.Fatal("unexpected startup level")
	}
	if err := service.SetLogLevel("debug"); err != nil {
		t.Fatal(err)
	}
	child.Debug("test.enabled")
	second.logger.Debug("test.enabled")
	if other.Len() != 0 {
		t.Fatal("level leaked into second instance")
	}
	for _, invalid := range []string{"", "warning", "panic", "fatal", "arbitrary-value"} {
		if err := service.SetLogLevel(invalid); err == nil || service.GetLogLevel() != "debug" {
			t.Fatal("accepted invalid level", invalid)
		}
	}
	if err := service.SetLogLevel("warn"); err != nil {
		t.Fatal(err)
	}
	child.Info("test.filtered")
	child.Warn("test.warning")
	manager.BeginStop(t.Context())
	if err := service.SetLogLevel("debug"); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatal("accepted change during shutdown", err)
	}
	logs.close()
	data, err := os.ReadFile(filepath.Join(dir, "logs", activeLog))
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{string(data), stderr.String()} {
		if strings.Contains(output, "test.before") || strings.Contains(output, "test.filtered") ||
			!strings.Contains(output, "test.enabled") || !strings.Contains(output, "test.warning") {
			t.Fatal(output)
		}
	}
	reopened := newAppLogs(dir, &stderr)
	defer reopened.close()
	if reopened.level.String() != "info" {
		t.Fatal("runtime change was persisted")
	}
}

func TestSlowSubscriberReportsOnlyDroppedCountAtShutdown(t *testing.T) {
	t.Setenv("WALLE_LOG_FORMAT", "json")
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	t.Setenv("WALLE_LOG_FILE", "1")
	t.Setenv("WALLE_LOG_LEVEL", "debug")
	a, err := New(Options{Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ch, unsub := a.bus.Subscribe("chat:event")
	defer unsub()
	for i := 0; i < cap(ch)+40; i++ {
		a.bus.Publish("chat:event", "private-payload")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "logs", activeLog))
	if err != nil {
		t.Fatal(err)
	}
	var found int
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var row struct {
			Event string
			Count int
		}
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		if row.Event == "eventbus.deliveries_dropped" {
			found++
			if row.Count != 40 {
				t.Fatal(row)
			}
		}
	}
	if found != 1 || bytes.Contains(data, []byte("private-payload")) {
		t.Fatal("unexpected drop diagnostics")
	}
}

func TestLogRotationAndShutdown(t *testing.T) {
	dir := t.TempDir()
	file, err := openLogFile(dir, 1024, true)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var wg sync.WaitGroup
	for worker := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 25 {
				if _, err := fmt.Fprintf(file, "{\"id\":%d,\"event\":\"test.record\"}\n", worker*25+i); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("late")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("late: %v", err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "logs", "walle.log*"))
	if err != nil || len(paths) < 2 {
		t.Fatalf("files=%v err=%v", paths, err)
	}
	seen := map[int]bool{}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(f)
		if strings.HasSuffix(path, ".gz") {
			gz, err := gzip.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			scanner = bufio.NewScanner(gz)
			defer gz.Close()
		}
		for scanner.Scan() {
			var row struct{ ID int }
			if err := json.Unmarshal(scanner.Bytes(), &row); err != nil || seen[row.ID] {
				t.Fatalf("bad row %s", scanner.Text())
			}
			seen[row.ID] = true
		}
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	if len(seen) != 100 {
		t.Fatalf("got %d rows", len(seen))
	}
}

func TestLogRetentionAndPermissions(t *testing.T) {
	dir := t.TempDir()
	file, err := openLogFile(dir, 6, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := file.Write([]byte("1234\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(filepath.Join(dir, "logs", "*.gz"))
	if err != nil || len(backups) != 5 {
		t.Fatalf("backups=%v err=%v", backups, err)
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(backups[0], old, old); err != nil {
		t.Fatal(err)
	}
	file, err = openLogFile(dir, 6, false)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := os.Stat(backups[0]); !os.IsNotExist(err) {
		t.Fatalf("expired archive remained: %v", err)
	}
}

func TestLoggingDoesNotBlockAppOrReopenAfterClose(t *testing.T) {
	t.Setenv("WALLE_LOG_FORMAT", "json")
	for _, mode := range []string{"enabled", "off", "invalid-path"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("WALLE_DATA_DIR", dir)
			t.Setenv("WALLE_LOG_FILE", "1")
			t.Setenv("WALLE_LOG_LEVEL", "info")
			t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")
			logs := filepath.Join(dir, "logs")
			if mode == "off" {
				t.Setenv("WALLE_LOG_FILE", "0")
			}
			if mode == "invalid-path" {
				if err := os.WriteFile(logs, []byte("preserve"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			a, err := New(Options{Workspace: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			a.logs.logger.Debug("test.debug")
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			a.logs.logger.Info("test.late")
			if mode == "off" {
				if _, err := os.Stat(logs); !os.IsNotExist(err) {
					t.Fatalf("unexpected logs %v", err)
				}
				return
			}
			if mode == "invalid-path" {
				if b, _ := os.ReadFile(logs); string(b) != "preserve" {
					t.Fatal("file replaced")
				}
				return
			}
			b, err := os.ReadFile(filepath.Join(logs, "walle.log"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte("test.")) || bytes.Contains(b, []byte(filepath.Base(dir))) {
				t.Fatalf("unexpected output %s", b)
			}
			for _, key := range []string{"startup.core_ready", "app.stopping", "caller", "schema_version"} {
				if !bytes.Contains(b, []byte(key)) {
					t.Fatalf("missing %s", key)
				}
			}
		})
	}
}
