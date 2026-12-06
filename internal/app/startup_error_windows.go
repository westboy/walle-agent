//go:build windows

package app

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func showStartupErrorDialog(title, message string) error {
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	messagePtr, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return err
	}
	if _, err := windows.MessageBox(0, messagePtr, titlePtr, windows.MB_OK|windows.MB_ICONERROR); err != nil {
		return fmt.Errorf("show startup dialog: %w", err)
	}
	return nil
}
