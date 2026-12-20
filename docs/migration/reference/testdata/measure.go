// The runner pairs this entry point with exactly one client in a fresh module.
// The observation code deliberately imports no SDK packages.
package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"time"
)

func main() {
	if err := measure(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func measure() error {
	g := runtime.NumGoroutine()
	files, err := os.ReadDir(".")
	if err != nil {
		return err
	}
	if len(files) != 0 {
		return fmt.Errorf("unexpected files before command: %d", len(files))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := exercise(ctx); err != nil {
		return err
	}
	runtime.ReadMemStats(&after)
	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "S02 %d %d %d\n", after.Mallocs-before.Mallocs, after.TotalAlloc-before.TotalAlloc, g)
	return nil
}
