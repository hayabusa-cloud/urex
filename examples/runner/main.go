// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

// Command runner demonstrates bounded interpretation with independent native retirement.
package main

import (
	"fmt"
	"log"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

func newRing() (*uring.Uring, error) {
	r, err := uring.New(func(o *uring.Options) {
		o.Entries = uring.EntriesPico
		o.LockedBufferMem = 1 << 18
		o.NotifySucceed = true
		o.MultiIssuers = true
	})
	if err != nil {
		return nil, err
	}
	if err = r.Start(); err != nil {
		return nil, err
	}
	return r, nil
}
func run() error {
	r, err := newRing()
	if err != nil {
		return err
	}
	o, err := newOwner(r, 4)
	if err != nil {
		r.Stop()
		return err
	}
	l := takt.NewLoop[*adapter, int32](newAdapter(o), 4, takt.WithMaxCompletions(4))
	_, _, err = l.SubmitExpr(kont.ExprPerform(operation{}))
	if err == nil {
		var values []int32
		values, err = l.Run()
		if err == nil {
			fmt.Println(values)
		}
	}
	l.Drain()
	o.stop()
	var bo iox.Backoff
	for !o.settled() {
		progress, e := o.service()
		if e != nil {
			if err == nil {
				err = e
			}
			bo.Wait()
			continue // Retain the owner and its GC roots until settlement.
		}
		if progress {
			bo.Reset()
		} else {
			bo.Wait()
		}
	}
	if e := o.release(); e != nil {
		return e
	}
	if e := r.Stop(); e != nil {
		return e
	}
	return err
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
