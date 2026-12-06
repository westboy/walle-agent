//go:build darwin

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
	script := `on run argv
display dialog (item 1 of argv) buttons {"OK"} with icon stop
end run`
	cmd := exec.CommandContext(ctx, "osascript", "-e", script, "--", title+"\n\n"+message)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("show startup dialog: %w: %s", err, output)
	}
	return nil
}
