// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package main

import (
	"testing"
	"time"

	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/zcall"
)

func TestNativeLiveWorkerHandoffPreservesResidual(t *testing.T) {
	fds := sockets(t)
	o := testOwner(t, 1)
	l := takt.NewLoop[*adapter, int32](newAdapter(o), 1, takt.WithMaxCompletions(1))
	defer l.Drain()
	resumes := 0
	m := kont.ExprBind(kont.ExprPerform(operation{kind: 1, fd: fds[0], buffer: make([]byte, 1)}), func(n int32) kont.Expr[int32] { resumes++; return kont.ExprReturn(n) })
	l.SubmitExpr(m)
	if _, err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	state := &execution{loop: l, native: o, deadline: deadline, serviceDebt: 7}
	old, new := worker{state}, worker{}
	if err := handoff(&old, &new, nil); err == nil {
		t.Fatal("accepted replacement that loses native custody")
	}
	if old.current != state || new.current != nil {
		t.Fatal("rejected handoff mutated ownership")
	}
	if err := handoff(&old, &new, o); err != nil {
		t.Fatal(err)
	}
	if old.current != nil || new.current != state || new.current.deadline != deadline || new.current.serviceDebt != 7 || new.current.native.records[0].buffer == nil {
		t.Fatal("handoff lost residual state")
	}
	if _, e := zcall.Write(uintptr(fds[1]), []byte{1}); e != 0 {
		t.Fatal(e)
	}
	values, err := new.current.loop.Run()
	if err != nil || len(values) != 1 || values[0] != 1 || resumes != 1 {
		t.Fatalf("%v %v resumes=%d", values, err, resumes)
	}
}
