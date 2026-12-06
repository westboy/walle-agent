//go:build linux

package app

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

func showStartupErrorDialog(title, message string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := exec.LookPath("zenity"); err == nil {
		if _, err := exec.CommandContext(ctx, "zenity", "--error", "--title", title, "--text", message).CombinedOutput(); err == nil {
			return nil
		}
	}
	if _, err := exec.LookPath("kdialog"); err == nil {
		if _, err := exec.CommandContext(ctx, "kdialog", "--title", title, "--error", message).CombinedOutput(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("no usable desktop dialog command")
}
