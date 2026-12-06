//go:build !windows

package app

import (
	"context"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func showFullAccessConfirmation(context.Context, application.Window, string) bool { return false }
