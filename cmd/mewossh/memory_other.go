//go:build !windows

package main

import (
	"mewossh/internal/ui/workspace"

	"github.com/egoist/mygo/ui"
)

func desktopContent(c *workspace.Controller) *ui.Content {
	return ui.View(c.View)
}
