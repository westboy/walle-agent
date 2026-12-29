package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"walle-agent/internal/storage"
)

const transientCheckpointVersion = 1

const maintenanceUsage = `用法：
  walle maintenance purge-transient-events [--apply] [--batch-size 2000] [--resume]
  walle maintenance purge-raw-thinking [--apply] [--batch-size 500]

维护命令默认 dry-run；--apply 会先生成 SQLite 一致性备份。
purge-transient-events 的 --resume 必须与 --apply 一起使用。
`

type transientCheckpoint struct {
	Version         int       `json:"version"`
	SelectionHash   string    `json:"selection_hash"`
	InitialEvents   int64     `json:"initial_events"`
	MaxRowID        int64     `json:"max_rowid"`
	TotalRuns       int       `json:"total_runs"`
	EligibleRuns    int       `json:"eligible_runs"`
	ProtectedRuns   int       `json:"protected_runs"`
	TotalEvents     int64     `json:"total_events"`
	EligibleEvents  int64     `json:"eligible_events"`
	ProtectedEvents int64     `json:"protected_events"`
	EligibleRunIDs  []string  `json:"eligible_run_ids"`
	ProtectedRunIDs []string  `json:"protected_run_ids"`
	LastRowID       int64     `json:"last_rowid"`
	Deleted         int64     `json:"deleted"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func newTransientCheckpoint(plan storage.TransientPurgePlan) transientCheckpoint {
	return transientCheckpoint{
		Version: transientCheckpointVersion, SelectionHash: plan.SelectionHash,
		InitialEvents: plan.InitialEvents, MaxRowID: plan.MaxRowID,
		TotalRuns: plan.TotalRuns, EligibleRuns: plan.EligibleRuns, ProtectedRuns: plan.ProtectedRuns,
		TotalEvents: plan.TotalEvents, EligibleEvents: plan.EligibleEvents, ProtectedEvents: plan.ProtectedEvents,
		EligibleRunIDs: append([]string(nil), plan.EligibleRunIDs...), ProtectedRunIDs: append([]string(nil), plan.ProtectedRunIDs...),
		UpdatedAt: time.Now().UTC(),
	}
}

func (c transientCheckpoint) plan() storage.TransientPurgePlan {
	return storage.TransientPurgePlan{
		SelectionHash: c.SelectionHash, InitialEvents: c.InitialEvents, MaxRowID: c.MaxRowID,
		TotalRuns: c.TotalRuns, EligibleRuns: c.EligibleRuns, ProtectedRuns: c.ProtectedRuns,
		TotalEvents: c.TotalEvents, EligibleEvents: c.EligibleEvents, ProtectedEvents: c.ProtectedEvents,
		EligibleRunIDs: append([]string(nil), c.EligibleRunIDs...), ProtectedRunIDs: append([]string(nil), c.ProtectedRunIDs...),
	}
}

func cmdMaintenanceWithContext(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("maintenance 需要子命令：purge-transient-events 或 purge-raw-thinking")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(maintenanceUsage)
		return nil
	case "purge-transient-events":
		return cmdPurgeTransientEvents(ctx, args[1:])
	case "purge-raw-thinking":
		return cmdPurgeRawThinking(ctx, args[1:])
	default:
		return fmt.Errorf("未知 maintenance 子命令 %q", args[0])
	}
}

func cmdPurgeTransientEvents(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("purge-transient-events", flag.ContinueOnError)
	flags.Usage = func() { fmt.Print(maintenanceUsage) }
	apply := flags.Bool("apply", false, "备份后执行清理；缺省只做 dry-run")
	batchSize := flags.Int("batch-size", 2000, "每批删除行数（1-5000）")
	resume := flags.Bool("resume", false, "从已保存 checkpoint 续跑")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("purge-transient-events 不接受位置参数")
	}
	if *batchSize < 1 || *batchSize > 5000 {
		return fmt.Errorf("--batch-size 必须在 1-5000 之间")
	}
	if *resume && !*apply {
		return fmt.Errorf("--resume 必须与 --apply 一起使用")
	}
	db, err := storage.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	repo := storage.NewTrajectoryRepo(db)
	var plan storage.TransientPurgePlan
	var checkpoint transientCheckpoint
	if *resume {
		checkpointPath := filepath.Join(db.DataDir(), "maintenance", "transient-events.json")
		checkpoint, err = loadTransientCheckpoint(checkpointPath)
		if err != nil {
			return err
		}
		if checkpoint.Version != transientCheckpointVersion {
			return fmt.Errorf("不支持的 transient-events checkpoint 版本 %d", checkpoint.Version)
		}
		plan = checkpoint.plan()
		progress, err := repo.ReconcileTransientPurgeResume(ctx, plan, checkpoint.LastRowID, checkpoint.Deleted)
		if err != nil {
			return err
		}
		checkpoint.LastRowID, checkpoint.Deleted = progress.LastRowID, progress.Deleted
	} else {
		plan, err = repo.PreviewTransientPurge(ctx)
		if err != nil {
			return err
		}
		if !*apply {
			return printTransientPurgePlan(plan, 0, false)
		}
		checkpoint = newTransientCheckpoint(plan)
	}
	backupPath, err := createMaintenanceBackup(ctx, db)
	if err != nil {
		return err
	}
	fmt.Printf("backup=%s\n", backupPath)
	checkpointPath := filepath.Join(db.DataDir(), "maintenance", "transient-events.json")
	if err := saveTransientCheckpoint(checkpointPath, checkpoint); err != nil {
		return err
	}
	for {
		batch, err := repo.PurgeTransientBatch(ctx, plan, checkpoint.LastRowID, *batchSize)
		if err != nil {
			_ = saveTransientCheckpoint(checkpointPath, checkpoint)
			return err
		}
		if batch.Deleted == 0 && batch.LastRowID == checkpoint.LastRowID && batch.Done {
			break
		}
		checkpoint.LastRowID = batch.LastRowID
		checkpoint.Deleted += batch.Deleted
		checkpoint.UpdatedAt = time.Now().UTC()
		if err := saveTransientCheckpoint(checkpointPath, checkpoint); err != nil {
			return err
		}
		if batch.Done {
			break
		}
	}
	remaining, err := repo.CountTransientEvents(ctx)
	if err != nil {
		return err
	}
	return printTransientPurgePlan(plan, checkpoint.Deleted, true, remaining)
}

func cmdPurgeRawThinking(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("purge-raw-thinking", flag.ContinueOnError)
	flags.Usage = func() { fmt.Print(maintenanceUsage) }
	apply := flags.Bool("apply", false, "备份后执行清理；缺省只做 dry-run")
	batchSize := flags.Int("batch-size", 500, "每批删除片段数（1-500）")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("purge-raw-thinking 不接受位置参数")
	}
	if *batchSize < 1 || *batchSize > 500 {
		return fmt.Errorf("--batch-size 必须在 1-500 之间")
	}
	db, err := storage.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	repo := storage.NewTrajectoryRepo(db)
	plan, err := repo.PreviewRawThinkingPurge(ctx)
	if err != nil {
		return err
	}
	if !*apply {
		fmt.Printf("raw_thinking messages=%d parts=%d bytes=%d applied=false\n", plan.Messages, plan.Parts, plan.Bytes)
		return nil
	}
	backupPath, err := createMaintenanceBackup(ctx, db)
	if err != nil {
		return err
	}
	fmt.Printf("backup=%s\n", backupPath)
	remaining := plan.PartIDs
	var deletedParts, deletedMessages int64
	for len(remaining) > 0 {
		consumed := min(*batchSize, len(remaining))
		batch, err := repo.PurgeRawThinkingBatch(ctx, storage.RawThinkingPurgePlan{PartIDs: remaining[:consumed]}, consumed)
		if err != nil {
			return err
		}
		deletedParts += batch.DeletedParts
		deletedMessages += batch.DeletedMessages
		remaining = remaining[consumed:]
	}
	fmt.Printf("raw_thinking messages=%d parts=%d bytes=%d deleted_messages=%d deleted_parts=%d applied=true\n",
		plan.Messages, plan.Parts, plan.Bytes, deletedMessages, deletedParts)
	return nil
}

func printTransientPurgePlan(plan storage.TransientPurgePlan, deleted int64, applied bool, remaining ...int64) error {
	remainingCount := plan.TotalEvents - deleted
	if len(remaining) > 0 {
		remainingCount = remaining[0]
	}
	fmt.Printf("transient_events runs=%d eligible_runs=%d protected_runs=%d events=%d eligible_events=%d protected_events=%d deleted=%d remaining=%d applied=%t\n",
		plan.TotalRuns, plan.EligibleRuns, plan.ProtectedRuns, plan.TotalEvents, plan.EligibleEvents, plan.ProtectedEvents,
		deleted, remainingCount, applied)
	return nil
}

func createMaintenanceBackup(ctx context.Context, db *storage.DB) (string, error) {
	directory := filepath.Join(db.DataDir(), "maintenance", "backups")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + ".db"
	destination := filepath.Join(directory, name)
	if err := db.BackupDatabase(ctx, destination); err != nil {
		return "", err
	}
	return destination, nil
}

func saveTransientCheckpoint(path string, checkpoint transientCheckpoint) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(checkpoint, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".transient-events-*.tmp")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

func loadTransientCheckpoint(path string) (transientCheckpoint, error) {
	var checkpoint transientCheckpoint
	payload, err := os.ReadFile(path)
	if err != nil {
		return checkpoint, err
	}
	if err := json.Unmarshal(payload, &checkpoint); err != nil {
		return checkpoint, err
	}
	return checkpoint, nil
}
