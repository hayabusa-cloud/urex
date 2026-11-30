// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package urex_test

import (
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
)

type workflowAssignment struct {
	harness     *workflowHarness
	serviceDebt int
}
type workflowWorker struct{ current *workflowAssignment }

// The admitted change transfers service authority over the same residual
// object. Reconstructing an empty frame would lose its accepted receipt.
func transferWorkflow(from, to *workflowWorker, provider *urex.Runtime) bool {
	if from == to || from.current == nil || to.current != nil || from.current.harness.rt != provider {
		return false
	}
	to.current, from.current = from.current, nil
	return true
}
func TestWorkflowLiveHandoff(t *testing.T) {
	for _, mode := range []string{"Lowered", "Direct", "Interpreted"} {
		t.Run(mode, func(t *testing.T) {
			checkWorkflowHandoff(t, newWorkflowHarness(t, mode))
		})
	}
}

// A checked graph may keep an accepted receipt at its last addressable node.
func TestWorkflowLastCounterHandoff(t *testing.T) {
	h := newWorkflowHarness(t, "Interpreted")
	h.source.nodes = lastReceiptGraph()
	checkWorkflowHandoff(t, h)
}

func lastReceiptGraph() []sourceNode {
	nodes := make([]sourceNode, 256)
	nodes[0] = sourceNode{Op: "receive", Next: 1, EOF: 4}
	nodes[1] = sourceNode{Op: "length", Max: 32, Next: 2, Else: 5}
	nodes[2] = sourceNode{Op: "build", Next: 3}
	nodes[3] = sourceNode{Op: "send", Next: 255}
	nodes[4] = sourceNode{Op: "end"}
	for i := 5; i < 254; i++ {
		nodes[i] = sourceNode{Op: "length", Max: i + 28, Next: 2, Else: i + 1}
	}
	nodes[254] = sourceNode{Op: "abort"}
	nodes[255] = sourceNode{Op: "receipt", Next: 0}
	return nodes
}

func checkWorkflowHandoff(t *testing.T, h *workflowHarness) {
	t.Helper()
	otherProvider := newWorkflowHarness(t, h.mode)
	sibling, err := h.f.Borrow(h.e, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := sibling.Abort(); err != nil {
			t.Error(err)
		}
	}()
	if n, err := h.peer.Write(h.input[:]); err != nil || n != len(h.input) {
		t.Fatal(n, err)
	}
	advances := 0
	var inputReturned func()
	pollLifetimeUntil(t, h.rt, func() bool {
		err := h.step()
		if err == urex.ErrMore {
			advances++
			if advances == 1 {
				inputReturned = urex.FramedInputWitnessForTest(t, h.f, h.e)
			}
		} else if err != urex.ErrWouldBlock {
			t.Fatalf("after %d advances, Step = %v before receipt service", advances, err)
		}
		return advances == 4 // receive, branch, build, accepted send
	})
	inputReturned()
	afterPoll, checkReturn := urex.FramedReturnWitnessForTest(t, h.f, h.e, sibling)
	due := time.Now().Add(time.Minute)
	if err := h.p.Deadline(h.e, due); err != nil {
		t.Fatal(err)
	}
	job := &workflowAssignment{h, 1}
	old, fresh := workflowWorker{job}, workflowWorker{}
	if transferWorkflow(&old, &fresh, otherProvider.rt) || old.current != job || fresh.current != nil || h.p.NextDeadline() != due {
		t.Fatal("accepted lost provider custody")
	}
	if !transferWorkflow(&old, &fresh, h.rt) || old.current != nil || fresh.current != job {
		t.Fatal("service authority did not move once")
	}
	if fresh.current.harness.p.NextDeadline() != due || fresh.current.serviceDebt != 1 {
		t.Fatal("handoff reset deadline or service debt")
	}
	w := fresh.current.harness
	read := 0
	deadline := time.Now().Add(3 * time.Second)
	var bo iox.Backoff
	for (read < len(w.output) || fresh.current.serviceDebt > 0) && time.Now().Before(deadline) {
		if err := w.rt.Poll(); err != nil && err != urex.ErrWouldBlock {
			t.Fatal(err)
		}
		afterPoll()
		if fresh.current.serviceDebt > 0 {
			err := w.step()
			if err == urex.ErrMore {
				fresh.current.serviceDebt--
			} else if err != urex.ErrWouldBlock {
				t.Fatal(err)
			}
		}
		if read < len(w.output) {
			n, err := w.peer.Read(w.output[read:])
			if n > 0 {
				read += n
			}
			if err != nil && err != iox.ErrWouldBlock {
				t.Fatal(err)
			}
		}
		if read < len(w.output) || fresh.current.serviceDebt > 0 {
			bo.Wait()
		}
	}
	if read != len(w.output) || w.input != w.output || fresh.current.serviceDebt != 0 {
		t.Fatal("handoff lost response or receipt retirement")
	}
	checkReturn()
}
