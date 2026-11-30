//go:build linux

package main

import (
	"context"
	"errors"
	"log"
	"time"

	"code.hybscloud.com/urex"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	rt, err := urex.NewRuntime(urex.NewEchoHandler(nil), urex.DefaultRuntimeOptions())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()

	if err := rt.Run(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}
