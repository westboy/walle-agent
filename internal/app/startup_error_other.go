//go:build !windows && !darwin && !linux

package app

import "fmt"

func showStartupErrorDialog(title, message string) error {
	return fmt.Errorf("startup dialog is not supported on this platform")
}
