// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestCheckedExampleMatchesEmission(t *testing.T) {
	b, err := os.ReadFile("../../examples/workflow/echo.json")
	if err != nil {
		t.Fatal(err)
	}
	var p program
	if err = json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	got, err := emit(p)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../examples/workflow/echo.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("regenerate echo.go")
	}
	for _, forbidden := range []string{"any", "interface{", "go func", "make(", "new(", "[]node"} {
		if bytes.Contains(got, []byte(forbidden)) {
			t.Fatalf("runtime machinery %q", forbidden)
		}
	}
}

func TestCleanupJoinRequiresTheSameOwnership(t *testing.T) {
	p := program{Package: "sample", Name: "Reply", Local: "int", Nodes: []node{
		{Op: "receive", Next: new(1), EOF: new(6)},
		{Op: "length", Max: new(1), Next: new(2), Else: new(3)},
		{Op: "build", Next: new(4)},
		{Op: "build", Next: new(4)},
		{Op: "send", Next: new(5)},
		{Op: "abort"},
		{Op: "end"},
	}}
	// Both build paths reach send with a Record and abort with a Receipt.
	code, err := emit(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := recognize(p, code); err != nil {
		t.Fatal(err)
	}

	// Bypass send on one branch. All nodes remain reachable, but abort can
	// now receive either an unaccepted Record or an accepted Receipt.
	p.Nodes[3].Next = new(5)
	if _, err := emit(p); err == nil || err.Error() != "node 5: incoming edges disagree about ownership" {
		t.Fatalf("mixed Record/Receipt join: got %v", err)
	}
}

func TestRejectInvalidOwnershipAndShapes(t *testing.T) {
	for _, nodes := range []string{
		`[{"op":"send","next":0}]`,
		`[{"op":"receive","next":1,"eof":1},{"op":"end"}]`,
		`[{"op":"receive","next":1,"eof":2},{"op":"receive","next":1,"eof":2},{"op":"end"}]`,
		`[{"op":"end"},{"op":"end"}]`,
		`[{"op":"sleep","next":0}]`,
		`[{"op":"end","next":0}]`,
		`[{"op":"receive","next":9,"eof":0}]`,
		`[{"op":"receive","next":0}]`,
	} {
		p := program{Package: "example", Name: "Task", Local: "int"}
		if err := json.Unmarshal([]byte(nodes), &p.Nodes); err != nil {
			t.Fatal(err)
		}
		if _, err := emit(p); err == nil {
			t.Fatalf("accepted %s", nodes)
		}
	}
	p := program{Package: "example", Name: "Task", Local: "[]byte", Nodes: []node{{Op: "end"}}}
	if _, err := emit(p); err == nil {
		t.Fatal("dynamic local shape")
	}
	p.Local = "bool"
	b, err := emit(p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("urex.Message")) || bytes.Contains(b, []byte("\"io\"")) {
		t.Fatal("unused carriers retained")
	}
}
