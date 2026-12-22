package app

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/services"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"golang.org/x/term"
)

type appLogs struct {
	logger *zap.Logger
	level  zap.AtomicLevel
	file   *logFile
	report *logWarning
}

// Zap 内部错误可能含路径。直接写固定提示，不能递归调用同一个 logger。
type logWarning struct {
	once   sync.Once
	stderr io.Writer
}

func (w *logWarning) Write(raw []byte) (int, error) {
	w.once.Do(func() { fmt.Fprintln(w.stderr, "[walle] 日志输出异常，请检查本地存储。") })
	return len(raw), nil
}

func newAppLogs(dir string, stderr io.Writer) *appLogs {
	raw := strings.TrimSpace(os.Getenv("WALLE_LOG_LEVEL"))
	if raw == "" {
		raw = "debug"
	}
	initial, levelErr := services.ParseLogLevel(raw)
	level := zap.NewAtomicLevelAt(initial)
	console := zapcore.Lock(zapcore.AddSync(stderr))
	tty, ok := stderr.(*os.File)
	color := ok && term.IsTerminal(int(tty.Fd())) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	logs := &appLogs{level: level, report: &logWarning{stderr: console}}
	cores := []zapcore.Core{newTextCore(console, level, true, color)}
	format := strings.ToLower(strings.TrimSpace(os.Getenv("WALLE_LOG_FORMAT")))
	if os.Getenv("WALLE_LOG_FILE") != "0" {
		file, err := openLogFile(dir, logLimit, format == "json")
		if err != nil {
			logs.report.Write(nil)
		} else {
			logs.file = file
			if format == "json" {
				cores = append(cores, newJSONCore(file, level))
			} else {
				cores = append(cores, newTextCore(file, level, false, false))
			}
		}
	}
	logs.logger = zap.New(zapcore.NewTee(cores...), zap.AddCaller(), zap.ErrorOutput(zapcore.AddSync(logs.report)))
	if levelErr != nil {
		logs.logger.Named("app").Warn("log.invalid_level")
	}
	if format != "" && format != "text" && format != "json" {
		logs.logger.Named("app").Warn("log.invalid_format")
	}
	return logs
}

func newJSONCore(file zapcore.WriteSyncer, level zap.AtomicLevel) zapcore.Core {
	cfg := zap.NewProductionEncoderConfig()
	cfg.MessageKey = "event"
	cfg.EncodeTime = func(t time.Time, enc zapcore.PrimitiveArrayEncoder) {
		enc.AppendString(t.UTC().Format("2006-01-02T15:04:05.000Z"))
	}
	return zapcore.NewCore(zapcore.NewJSONEncoder(cfg), file, level).With([]zap.Field{zap.Int("schema_version", 1)})
}

// 即使磁盘故障也须完成 SQLite 收尾并释放目录锁。
func (l *appLogs) close() {
	if l.file != nil {
		if err := l.file.Close(); err != nil {
			l.report.Write(nil)
		}
	}
}
