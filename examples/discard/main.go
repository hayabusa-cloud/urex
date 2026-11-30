//go:build linux

package main

import (
	"context"
	"errors"
	"log"

	"code.hybscloud.com/urex"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	rt, err := urex.NewRuntime(urex.DiscardHandler{}, urex.DefaultRuntimeOptions())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := rt.Start(ctx); err != nil {
		return err
	}
	defer rt.Stop()
	if err := rt.Poll(); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
		return err
	}
	return nil
}
