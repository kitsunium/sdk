package main

import (
	"context"
	"fmt"
	"io"

	"github.com/kitsunium/sdk/framework/app"
)

func exercise(ctx context.Context) error {
	service := app.NewService("line", "Print one line.")
	service.CLI("render", "Render a line.", func(_ context.Context, _ []string, s app.Stdio) int {
		if _, err := io.WriteString(s.Out, "ok\n"); err != nil {
			return 1
		}
		return 0
	}, app.DefaultCommand(), app.FailSafe())
	if code := app.NewApp("reference", service).Main(ctx, nil); code != 0 {
		return fmt.Errorf("command exit %d", code)
	}
	return nil
}
