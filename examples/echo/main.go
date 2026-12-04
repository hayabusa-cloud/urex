//go:build linux

package main

import (
	"context"
	"log"
	"time"

	"code.hybscloud.com/urex"
)

func main() {
	rt, err := urex.NewRuntime(urex.NewEchoHandler(nil), urex.DefaultRuntimeOptions())
	if err != nil {
		log.Fatal(err)
	}
	if err := run(rt); err != nil {
		log.Fatal(err)
	}
}

func run(rt *urex.Runtime) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()

	err := rt.Run(ctx)
	if err == context.DeadlineExceeded {
		return nil
	}
	return err
}
