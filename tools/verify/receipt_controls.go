// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type receiptControl struct {
	name, file, before, after, verdict string
}

const outputClosed = "c == nil || c.outputEnd || f.runtime.isStopping() || !e.owner.slots[e.slot].life.live()"
const outputEndGuard = "c.outputEnd && !c.outputDone && c.head < 0 && e.owner.slots[e.slot].life.live()"

// Scope each replacement to fill6. Other operation encoders store several
// of the same fields at textually identical assignments.
const fill6Stores = `func (slot submitSlot) fill6(sqeCtx SQEContext, ioprio uint16, off uint64, addr uint64, n int, uflags uint32) {
	e := slot.sqe
	e.opcode = sqeCtx.Op()
	e.flags = sqeCtx.Flags()
	e.ioprio = ioprio
	e.fd = sqeCtx.FD()
	e.off = off
	e.addr = addr
	e.len = uint32(n)`

const connectRevocation = `if state != nil && state.endpoint.owner != nil {
			e := state.endpoint
			if f := r.opts.Framed; f != nil {
				f.conns[e.slot].failInput(err)
			}
			e.owner.stop(e)
		}`

const connectReturn = connectRevocation + `
		r.handler.HandleError(ctx, err)
	}
	if r.sends[conn] != state {
		return
	}
	if closeErr := r.disconnectConn(ctx, conn); closeErr != nil {
		r.handler.HandleError(ctx, closeErr)
	}`

// Apply a typed change at a unique source site and send it through the same
// recognizers and Lean checker as the candidate. The verifier also requires a
// diagnostic on the intended theorem, so a missing import cannot pass a control.
func checkReceiptControls(source, proofs, out string, hashes map[string]string, codec codecInput, candidate []string) {
	controls := []receiptControl{
		{"NotifyInsideGuard", "policy.go", "\t\t\treturn ErrPolicyGuard", "\t\t\tp.state.abort(e, ErrPolicyGuard)\n\t\t\treturn ErrPolicyGuard", "frontier_check_quiet"},
		{"NotifyInsideSubmit", "runtime.go", "func (r *Runtime) submitSend(conn Conn, state *connSendState) error {\n\tif err := r.policyEligibility(conn); err != nil {\n\t\treturn err",
			"func (r *Runtime) submitSend(conn Conn, state *connSendState) error {\n\tif err := r.policyEligibility(conn); err != nil {\n\t\tr.stopExpiredEndpoint(conn, err)\n\t\treturn err", "submit_check_quiet"},
		{"ResetOnPositiveRead", "native_runtime.go", "// The owner pump parses once", "c.decoder.Reset()\n\t\t// The owner pump parses once", "read_residue_preserved"},
		{"ResetBeforeFinish", "native_runtime.go", "if err := c.decoder.Finish();", "c.decoder.Reset()\n\tif err := c.decoder.Finish();", "eof_residue_preserved"},
		{"ForgetPartialHeader", "framer/decoder.go", "d.read != 0 || d.remaining != 0", "d.remaining != 0", "header_is_truncated"},
		{"ForgetPartialBody", "framer/decoder.go", "d.read != 0 || d.remaining != 0", "d.read != 0", "payload_is_truncated"},
		{"ClaimSilentSendReport", "policy_state.go", "if s == nil || s.life.stopped() {\n\t\treturn false", "if s == nil || s.life.stopped() {\n\t\treturn true", "silent_exit"},
		{"ForgetPolicySendReport", "policy_state.go", "_ = r.finishDispatch(nil)\n\t}\n\treturn true", "_ = r.finishDispatch(nil)\n\t}\n\treturn false", "notifying_exit"},
		{"LoseFrontierSendReport", "runtime.go", "return 0, err, reported", "return 0, err, reported && false", "frontier_relay"},
		{"LoseSubmitSendReport", "runtime.go", "return receipt, err, reported", "return receipt, err, reported && false", "submit_relay"},
		{"RepeatEffectSendReport", "effhandler.go", "if reported {\n\t\t\th.discard(cc)", "if reported && false {\n\t\t\th.discard(cc)", "effect_owns"},
		{"RepeatHelperSendReport", "handlers.go", "err == nil || reported || errors.Is(err, ErrWouldBlock)", "err == nil || reported && false || errors.Is(err, ErrWouldBlock)", "helper_owns"},
		{"MissingOutboundDescriptor", "runtime.go", "\tendpoint.owner.slots[endpoint.slot].admission.Conn = conn\n", "", "outbound_descriptor"},
		{"WrongSendRouteFD", "native_runtime.go", "rememberRoute(tok, runtimeRouteSend, int32(conn))", "rememberRoute(tok, runtimeRouteSend, int32(0))", "route_descriptor"},
		{"WrongCompletionFD", "runtime.go", "r.onSend(ctx, view, route.fd)", "r.onSend(ctx, view, 0)", "matching_send_fd"},
		{"WrongCompletionResident", "runtime.go", "r.opts.Framed.written(&r.opts.Framed.conns[state.endpoint.slot], cqe)",
			"r.opts.Framed.written(&r.opts.Framed.conns[0], cqe)", "matching_send_resident"},
		{"SubmitQueueTail", "native_runtime.go", "r := &c.records[c.head]\n\tif r.host",
			"r := &c.records[c.tail]\n\tif r.host", "submitted_queue_head"},
		{"AdmitUnsealedDraft", "native.go", "c, r := d.lookup(frameSealed)", "c, r := d.lookup(frameDraft)", "accepted_phase"},
		{"OfferReusedRecord", "native.go", "r.generation != d.generation || r.phase != phase", "r.phase != phase", "record_identity"},
		{"CompleteQueueTail", "native_runtime.go", "r := &c.records[c.head]\n\tr.host = false",
			"r := &c.records[c.tail]\n\tr.host = false", "matching_send_head"},
		{"UnmarkedFramedSend", "native_runtime.go", "r.host = true\n\tf.runtime.rememberRoute", "r.host = false\n\tf.runtime.rememberRoute", "issued_head_held"},
		{"RetainCompletedHead", "native_runtime.go", "r := &c.records[c.head]\n\tr.host = false",
			"r := &c.records[c.head]\n\tr.host = true", "completed_head_free"},
		{"LostPartialProgress", "native_runtime.go", "r.offset += int(cqe.Res)\n\tif r.offset ==", "r.offset += 0\n\tif r.offset ==", "acknowledged_offset"},
		{"RestartFramedAttempt", "native_runtime.go", "off := r.offset\n\tif off < r.headerLen", "off := 0\n\tif off < r.headerLen", "submitted_offset"},
		{"SkipFirstFrameByte", "native.go", "frameDraft, n, size, 0, 0, -1", "frameDraft, n, size, 0, 1, -1", "borrowed_offset"},
		{"CompleteAfterHeader", "native_runtime.go", "if r.offset == r.headerLen+r.length", "if r.offset == r.headerLen", "complete_frame"},
		{"ConnectLostKernelCause", "runtime.go", "r.failConnect(ctx, conn, err)\n\t\treturn\n\t}\n\tdelete(r.pendingConns, conn)",
			"r.failConnect(ctx, conn, ErrClosed)\n\t\treturn\n\t}\n\tdelete(r.pendingConns, conn)", "connect_host_cause"},
		{"ConnectUnpublished", "runtime.go", "f.conns[e.slot].failInput(err)", "", "connect_input"},
		{"ConnectStillLive", "runtime.go", "e.owner.stop(e)", "", "connect_revoked"},
		{"ConnectGenericCause", "runtime.go", "f.conns[e.slot].failInput(err)", "f.conns[e.slot].failInput(ErrClosed)", "connect_input"},
		{"FramedOnlyStop", "runtime.go", connectRevocation,
			strings.Replace(connectRevocation, "\n\t\t\t}\n\t\t\te.owner.stop(e)", "\n\t\t\t\te.owner.stop(e)\n\t\t\t}", 1), "terminal_raw_revoked"},
		{"UnboundSilent", "runtime.go", connectReturn,
			strings.Replace(connectReturn, "\n\t\t}\n\t\tr.handler.HandleError(ctx, err)", "\n\t\t\tr.handler.HandleError(ctx, err)\n\t\t}", 1), "terminal_unbound_report"},
		{"LostRawSendAdmission", "runtime.go", "delete(r.sends, conn)\n\t}\n\tr.finishConnIO(ctx, conn, state, err)",
			"delete(r.sends, conn)\n\t}\n\tr.finishConnIO(ctx, conn, nil, err)", "terminal_arguments"},
		{"LostRawReceiveCause", "runtime.go", "r.finishConnIO(ctx, conn, state, err)\n}\n\nfunc (r *Runtime) onSend",
			"r.finishConnIO(ctx, conn, state, ErrClosed)\n}\n\nfunc (r *Runtime) onSend", "terminal_arguments"},
		{"LostReceiveArmAdmission", "runtime.go", "r.finishConnIO(ctx, conn, r.sends[conn], err)",
			"r.finishConnIO(ctx, conn, nil, err)", "terminal_arguments"},
		{"ConsumedOutboundPermit", "policy_state.go", "p.outbound--", "p.outbound++", "outbound_debit"},
		{"BypassedOutboundCapacity", "policy.go", "count >= limit || p.state.free < 0", "count >= limit && p.state.free < 0", "outbound_gate"},
		{"ConnectLateRevocation", "runtime.go", connectRevocation + "\n\t\tr.handler.HandleError(ctx, err)", "r.handler.HandleError(ctx, err)\n\t\t" + connectRevocation, "connect_revoked"},
		{"ConnectCloseReplacement", "runtime.go", connectReturn, strings.Replace(connectReturn, "r.sends[conn] != state", "false", 1), "connect_close_owner"},
		{"ConnectRepeatCause", "runtime.go", connectReturn, strings.Replace(connectReturn, "HandleError(ctx, closeErr)", "HandleError(ctx, err)", 1), "connect_close_error"},
		{"ConnectSilentClose", "runtime.go", connectReturn, strings.Replace(connectReturn, "r.handler.HandleError(ctx, closeErr)", "", 1), "connect_close_error"},
		{"ConnectOfferAfterStop", "native.go", outputClosed, "c == nil || c.outputEnd || f.runtime.isStopping() && !e.owner.slots[e.slot].life.live()", "connect_revoked"},
		{"ConnectInboxCause", "inbox.go", "return Message{}, c.inputErr", "return Message{}, ErrClosed", "connect_input"},
		{"EraseSendToken", "uring/submit_state.go", "slot.sqe.userData = sqeCtx.Raw()", "slot.sqe.userData = 0", "send_token"},
		{"PayloadOrdinal", "native_runtime.go", "c.blocks[r.blocks[block]][off%8192", "c.blocks[block][off%8192", "send_block"},
		{"DraftOrdinal", "native.go", "c.blocks[r.blocks[segment]][:n:n]", "c.blocks[segment][:n:n]", "draft_block"},
		{"DraftBlockCapacity", "native.go", "c.blocks[r.blocks[segment]][:n:n]", "c.blocks[r.blocks[segment]][:n]", "view_capacity"},
		{"DraftShortStride", "native.go", "min(8192, r.size-segment*8192)", "min(8192, r.size-segment*4096)", "one_byte_tail"},
		{"DraftNegativeSegment", "native.go", "r == nil || segment < 0 || segment >= r.count", "r == nil || segment >= r.count", "valid_segment"},
		{"DraftStoredSize", "native.go", "frameDraft, n, size, 0, 0, -1", "frameDraft, n, n, 0, 0, -1", "borrowed_size"},
		{"DraftRoundedDown", "native.go", "n := (size + 8191) / 8192", "n := size / 8192", "borrowed_count"},
		{"RestartPayload", "native_runtime.go", "[off%8192 : end : end]", "[0%8192 : end : end]", "send_start"},
		{"ReceiptBeforeStop", "policy_state.go", "p.stop(e)\n\tif failedSend != nil {\n\t\tr.opts.Framed.complete(failedSend, reason)\n\t}", "if failedSend != nil {\n\t\tr.opts.Framed.complete(failedSend, reason)\n\t}\n\tp.stop(e)", "failed_head_stopped"},
		{"ReplaceDrainedEOF", "native_runtime.go", "c.inputErr == nil && (!c.inputEnd || c.inboxLength > 0)", "c.inputErr == nil", "prior_input"},
		{"FinishEnclosingEnd", "native_runtime.go", "if ownsDispatch {\n\t\t_ = rt.finishDispatch(nil)", "if rt.dispatchActive {\n\t\t_ = rt.finishDispatch(nil)", "end_continuation"},
		{"FinishEnclosingFailure", "policy_state.go", "if ownsDispatch {\n\t\t_ = r.finishDispatch(nil)", "if r.dispatchActive {\n\t\t_ = r.finishDispatch(nil)", "failure_continuation"},
		{"OpenDuringShutdown", "native_runtime.go", "!rt.dispatchActive && !rt.shutdownActive", "!rt.dispatchActive", "entry_guard"},
		{"KeepCallbackDepth", "native_runtime.go", "p.depth--", "p.depth++", "depth_updates"},
		{"RetireDuringShutdown", "policy_state.go", "p.depth != 0 || p.runtime != nil && (p.runtime.dispatchActive || p.runtime.shutdownActive)", "p.depth != 0 || p.runtime != nil && p.runtime.dispatchActive", "retirement_guard"},
		{"VacantReceiptDepth", "native_runtime.go", "c.endpoint.owner.depth++", "c.endpoint.owner.depth--", "depth_updates"},
		{"LeaveDispatchActive", "runtime.go", "r.dispatchActive = false\n\tif r.opts.Policy != nil", "r.dispatchActive = true\n\tif r.opts.Policy != nil", "flag_before_finalizer"},
		{"IncrementalExternalFinish", "runtime.go", "return r.endDispatch(dispatchErr, true)", "return r.endDispatch(dispatchErr, false)", "waiting_mode"},
		{"UnpublishedResident", "policy_state.go", "return policyLive", "return policyReserved", "publication_table"},
		{"UnsettledResident", "policy_state.go", "return r == policySettled", "return r == policyVacant", "settlement_test"},
		{"SettleBeforeRollbackStop", "policy_state.go", "p.reject(e)\n\tp.stop(e)\n\tp.settle(e)", "p.reject(e)\n\tp.settle(e)\n\tp.stop(e)", "rollback_settles_live"},
		{"ReverseResidentGeneration", "policy.go", "s.generation++", "s.generation--", "generation_step"},
		{"RestoreExhaustedResident", "policy.go", "if s.generation == 0 {\n\t\tp.state.reject(Endpoint{})", "if s.generation == 0 {\n\t\tp.state.free = i\n\t\tp.state.reject(Endpoint{})", "wrapped_slot_consumed"},
		{"OtherAdmissionPermit", "policy.go", "if a.Outbound {\n\t\tcount, limit =", "if !a.Outbound {\n\t\tcount, limit =", "directional_read"},
		{"OtherAdmissionDebit", "policy.go", "if a.Outbound {\n\t\tp.state.outbound++", "if !a.Outbound {\n\t\tp.state.outbound++", "directional_debit"},
		{"SilentResidentExhaustion", "policy.go", "if s.generation == 0 {\n\t\tp.state.reject(Endpoint{})", "if s.generation == 0 {", "exhausted_reported"},
		{"BorrowedPayloadLength", "native.go", "r.length = length", "r.length = r.size", "committed_payload"},
		{"BorrowedHeaderLength", "native.go", "r.header[:], uint64(length), nil", "r.header[:], uint64(r.size), nil", "framed_length"},
		{"WrongPrepareClass", "native.go", "Blocks: f.options.InputBlocks, Requests: 2}, false)", "Blocks: f.options.InputBlocks, Requests: 2}, true)", "prepare_classes"},
		{"ShortPrepareControl", "native.go", "e.owner.reserve(e, Resources{Requests: 2}, true)", "e.owner.reserve(e, Resources{Requests: 1}, true)", "prepare_requests"},
		{"RefundUnissuedControl", "native.go", "_ = input.Return()", "_ = control.Return()", "rollback_local"},
		{"ExchangePreparedTickets", "native.go", "c.inputCharge, c.controlCharge = input, control", "c.inputCharge, c.controlCharge = control, input", "published_locals"},
		{"OtherPreparedResident", "native.go", "c := &f.conns[e.slot]\n\tc.endpoint = e", "c := &f.conns[0]\n\tc.endpoint = e", "prepared_resident"},
		{"MissingDebit", "policy_budget.go", "*used = used.sub(c.amount)", "*used = used.add(Resources{})", "debit_certified"},
		{"KeepOutputGeneration", "native.go", "c.records[i].generation = 0", "c.records[i].generation = c.records[i].generation", "fresh_storage_generations"},
		{"KeepMessageGeneration", "native.go", "c.messages[i].generation = 0", "c.messages[i].generation = c.messages[i].generation", "fresh_storage_generations"},
		{"KeepInputGeneration", "native.go", "c.inputs[i].generation = 0", "c.inputs[i].generation = c.inputs[i].generation", "fresh_storage_generations"},
		{"ReverseClaimGeneration", "policy_budget.go", "c.generation++", "c.generation--", "claim_generation"},
		{"OverdrawClaimBudget", "policy_budget.go", "n < 0 || n > b[i]", "n < 0 || n-1 > b[i]", "claim_budget_component"},
		{"RestoreExhaustedClaim", "policy_budget.go", "if c.generation == 0 {\n\t\treturn", "if c.generation == 0 {\n\t\t*free = i\n\t\treturn", "overflow_removes_head"},
		{"SpendReusedClaim", "policy_budget.go", "!c.live || c.generation != r.generation", "!c.live", "claim_return_guard"},
		{"ShortBooking", "native.go", "Spans: n + headerSpans", "Spans: headerSpans", "booking_certified"},
		{"BorrowBlockOrdinal", "native.go", "r.blocks[j] = c.free[c.freeN]", "r.blocks[j] = j", "borrow_block_id"},
		{"ReleaseBlockOrdinal", "native.go", "c.free[c.freeN] = r.blocks[i]", "c.free[c.freeN] = i", "release_block_id"},
		{"UnpublishedRelease", "native.go", "r.result.Released = true", "r.result.Released = false", "publishes_release"},
		{"ShortOutputRecord", "native.go", "[2]int", "[1]int", "record_fits"},
		{"PhantomQueueHead", "native.go", "c.record, c.head, c.tail = 0, -1, -1", "c.record, c.head, c.tail = 0, 0, -1", "empty_ends"},
		{"LostQueueLink", "native.go", "c.records[c.tail].next = d.slot", "c.records[c.tail].next = -1", "linked_slot"},
		{"OldQueueTail", "native.go", "c.tail = d.slot", "c.tail = c.head", "last_slot"},
		{"DropNextHead", "native_runtime.go", "c.head = r.next", "c.head = -1", "popped_head"},
		{"ReleaseQueueTail", "native_runtime.go", "i := c.head\n\tr := &c.records[i]\n\tc.head = r.next",
			"i := c.head\n\tr := &c.records[c.tail]\n\tc.head = r.next", "completed_slot"},
		{"NotifyAdvancedHead", "native_runtime.go", "r.phase = frameReceipt\n\tf.notify(c, i)",
			"r.phase = frameReceipt\n\tf.notify(c, c.head)", "completion_notice"},
		{"RepeatHeadNotice", "native_runtime.go", "first := !r.result.Done", "first := true", "first_notice"},
		{"LoseHeldSuffix", "native_runtime.go", "i = r.next", "i = -1", "saved_head_link"},
		{"EarlyReuse", "native.go", "!x.result.Done || !x.result.Released", "!x.result.Done", "certified"},
		{"DeferredClaim", "policy_state.go", "if p.slots[i].claims == 0 {", "if true {", "recheck_certified"},
		{"WrongMessageTicket", "assembly.go", "charge, generation := m.charge, m.generation", "charge, generation := c.records[0].charge, m.generation", "message_keeps_live_output"},
		{"WrongSpanBlock", "assembly.go", "&c.inputs[span.block]", "&c.inputs[min(span.block, 0)]", "span_identity"},
		{"OnlyFirstSpan", "assembly.go", "range m.spans[:m.count]", "range m.spans[:min(1, m.count)]", "all_spans"},
		{"KeepMessagePin", "assembly.go", "b.loans--", "b.loans++", "drop_span"},
		{"OldMessageGeneration", "inbox.go", "r.phase != messageTaken || r.generation != m.generation", "r.phase != messageTaken", "taken_lookup"},
		{"CloseBeforeCancel", "runtime.go", "route.fd == int32(conn) {\n\t\t\thasTargets = true", "route.fd == int32(conn) {\n\t\t\thasTargets = false", "cancel_still_blocks"},
		{"ReusedCancelToken", "runtime.go", "live && control.kind == runtimeRouteCancel && control.cancelPeer == tok", "live && control.kind == runtimeRouteCancel && true", "recycled_token_preserved"},
		{"LastRefusal", "native_runtime.go", "waiting = true\n\t\t\t\tif next < 0 {", "waiting = true\n\t\t\t\tif true {", "first_refusal"},
		{"LastReader", "native_runtime.go", "inputPrepared && next < 0", "inputPrepared && true", "first_reader"},
		{"UnpreparedReader", "native_runtime.go", "c.state.receiving == inputPrepared", "c.state.receiving != inputPrepared", "pressure_serves_output"},
		{"DropTailRead", "native_runtime.go", "steps := n + start%2", "steps := n", "range_correct"},
		{"ShortOffsetSweep", "native_runtime.go", "steps = 2 * n", "steps = n", "range_correct"},
		{"SkipOffsetSlot", "native_runtime.go", "i = (start + step) / 2", "i = start/2 + step", "index_correct"},
		{"ForgetReadLag", "native_runtime.go", "slot -= lag", "slot -= 0", "reader_correct"},
		{"RepeatFrontRead", "native_runtime.go", "if rx {", "if true {", "split_correct"},
		{"RepeatTailOutput", "native_runtime.go", "if !tx {\n\t\t\tcontinue", "if false {\n\t\t\tcontinue", "split_correct"},
		{"RepeatTailDecode", "native_runtime.go", "if tx {", "if true {", "split_correct"},
		{"ForgetSendDirection", "native_runtime.go", "next = 2*i + 1", "next = 2 * i", "send_position"},
		{"WrongFront", "native_runtime.go", "if step == 0 {", "if step != 0 {", "front_correct"},
		{"CountLocalCompletion", "native_runtime.go", "posted || head.host", "posted || !head.host", "post_correct"},
		{"SkipWithoutPost", "native_runtime.go", "if posted && waiting {", "if waiting {", "resume_correct"},
		{"StallWriters", "native_runtime.go", "next += 2", "next += 0", "resume_correct"},
		{"PressureStopsPump", "native_runtime.go", "if err := f.runtime.startRecv(conn, &c.state); err != ErrWouldBlock", "if err := f.runtime.startRecv(conn, &c.state); err != nil", "pressure_serves_output"},
		{"VisitAfterShutdown", "native_runtime.go", "if f.runtime.isStopping() {\n\t\t\tbreak", "if false {\n\t\t\tbreak", "scan_stop_correct"},
		{"DeliverAfterShutdown", "native_runtime.go", "if f.runtime.isStopping() {\n\t\t\t\tbreak", "if false {\n\t\t\t\tbreak", "callback_stop_correct"},
		{"SubmitAfterDecoderShutdown", "native_runtime.go", "if !e.owner.slots[e.slot].life.live() || f.runtime.isStopping() {",
			"if !e.owner.slots[e.slot].life.live() {", "pump_body_correct"},
		{"GracefulEndAfterStop", "native_runtime.go", outputEndGuard + " && !f.runtime.isStopping()", outputEndGuard, "receipt_stop"},
		{"RetiredOnly", "runtime.go", "return r.stopRequested || r.stopped", "return r.stopped", "request_cuts"},
		{"KeepSuccessfulContext", "runtime.go", "cqe == nil || cqe.Ext == nil || cqe.HasMore() || r.ring == nil", "cqe == nil || cqe.Ext == nil || cqe.HasMore() || r.ring == nil || cqe.Res >= 0", "returns_success"},
		{"KeepFailedContext", "runtime.go", "cqe == nil || cqe.Ext == nil || cqe.HasMore() || r.ring == nil", "cqe == nil || cqe.Ext == nil || cqe.HasMore() || r.ring == nil || cqe.Res < 0", "returns_failure"},
		{"MissingRetiredContext", "runtime.go", "r.settleCancel(cqe, route.retiredTarget)", "r.settleCancel(cqe, nil)", "selects_held_target"},
		{"OmittedCancelTarget", "runtime.go", "r.recycleCompletionExt(&uring.ExtCQE{Ext: retiredTarget})", "r.recycleCompletionExt(&uring.ExtCQE{Ext: nil})", "selects_held_target"},
		{"InvertedCancelOffer", "runtime.go", "if loadToken(ext) != 0 {", "if loadToken(ext) == 0 {", "selects_private_when_idle"},
		{"InvertedCancelReturn", "runtime.go", "if cqe.Ext == &r.cancelSQE {", "if cqe.Ext != &r.cancelSQE {", "keeps_private_name"},
		{"InvertedWriterReturn", "runtime.go", "if cqe.Ext == &r.writeSQE {", "if cqe.Ext != &r.writeSQE {", "keeps_writer_name"},
		{"InvertedWriterOffer", "runtime.go", "if state.waiting[rawSend] {", "if !state.waiting[rawSend] {", "queued_only"},
		{"PolledPoolFirst", "backend.go", "if loadToken(ext) != 0 {", "if loadToken(ext) == 0 {", "direct_offer"},
		{"PolledWrongAllocator", "backend.go", "if ext == b.controlSQE {", "if ext != b.controlSQE {", "direct_origin"},
		{"ForgetLastPin", "backend.go", "if hold.pending != 0 {", "if hold.pending > 1 {", "ledger_step"},
		{"DelayPinnedControl", "backend.go", "if ext.UserData[trackedControlOffset] != 0 {",
			"if ext.UserData[trackedControlOffset] != 0 && b.controlTargets[loadToken(ext)].pending == 0 {", "ledger_step"},
		{"IgnoreLiveStream", "stream_backend.go", "if b.routes.Len() == 0 {", "if b.routes.Len() >= 0 {", "live_route_waits"},
		{"IgnoreHiddenControl", "stream_backend.go", "if len(b.backend.controlTargets) == 0 {", "if len(b.backend.controlTargets) >= 0 {", "hidden_control_waits"},
		{"CancelStaleGeneration", "stream_backend.go", "route.generation != id.Generation()", "route.generation == id.Generation()", "stale_route_refused"},
		{"ControlWithoutReserve", "backend.go", "case backendOp[controlContext]:\n\t\treturn submitPolledControl(b, op, completionOneShot)", "case backendOp[controlContext]:\n\t\treturn submitBackendOpOwned(b, op, completionOneShot)", "control_class"},
		{"RepeatSettledCancellation", "stream_backend.go", "!route.cancelled && b.backend.controlTargets[tok].pending == 0", "b.backend.controlTargets[tok].pending == 0", "no_repeated_sweep"},
		{"ForgetNamedSuccess", "stream_backend.go", "route.cancelled = true", "route.cancelled = false", "successful_named_settled"},
		{"SettleNamedFailure", "stream_backend.go", "res < 0 && !anonymous", "res < 0 && anonymous", "failed_named_retryable"},
		{"SkipNativePollTurn", "loop_backend.go", "if b.missing != noMissingReply {", "if b.missing == missingReplyReady {", "native_poll_due"},
		{"AcceptForeignCancellation", "loop_backend.go", "cancel.stream == nil || cancel.stream != b.backend.stream || cancel.id.IsZero()", "cancel.stream == nil || cancel.id.IsZero()", "foreign_refused"},
		{"SettleAfterCallback", "runtime.go", "r.settleCompletion(tok, route, cqe)", "defer r.settleCompletion(tok, route, cqe)", "settles_before_callback"},
		{"NilCompletionRead", "runtime.go", "cqe == nil || cqe.Ext == nil || cqe.HasMore() || r.ring == nil", "cqe.Ext == nil || cqe == nil || cqe.HasMore() || r.ring == nil", "nil_completion"},
		{"ShortRouteProvision", "runtime.go", "4*len(opts.Framed.conns) + 2", "1", "resident_route_capacity"},
		{"ForeignRoutePopulation", "runtime.go", "4*len(opts.Framed.conns) + 2", "4*len(rt.datagrams) + 2", "resident_route_capacity"},
		{"CountingLiveRoute", "route_table.go", "if !table.fixed[i].live {\n\t\t\ttable.count++", "if table.fixed[i].live {\n\t\t\ttable.count++", "count_at_vacancy"},
		{"UnpublishedRoute", "route_table.go", "fixedTokenRoute[V]{tok, value, true}", "fixedTokenRoute[V]{tok, value, false}", "publishes_live_route"},
		{"SkipFirstRoute", "route_table.go", "if x.live && !fn(x.token, x.value) {", "if i != 0 && x.live && !fn(x.token, x.value) {", "includes_every_slot"},
		{"StopAfterLiveRoute", "route_table.go", "if x.live && !fn(x.token, x.value) {", "if x.live && fn(x.token, x.value) {", "visitor_returns"},
		{"WalkPastMatch", "route_table.go", "table.fixed[i].token != tok", "table.fixed[i].token == tok", "stops_at_token"},
		{"KeptOldHole", "route_table.go", "i = j\n", "i = i\n", "hole_after_copy"},
		{"GrowingRouteOnDelete", "route_table.go", "table.count--", "table.count++", "count_after_delete"},
		{"MissHomeCollision", "route_table.go", "(j-home)&mask >= (j-i)&mask", "(j-home)&mask > (j-i)&mask", "move_at_home"},
		{"ReloadedReceiptLink", "native_runtime.go", "i = next\n", "i = min(next, r.next)\n", "saved_successor"},
		{"OtherReceiptSlot", "native_runtime.go", "Draft{f, c.endpoint, i, c.records[i].generation}", "Draft{f, c.endpoint, 0, c.records[i].generation}", "notified_slot"},
		{"OtherReceiptGeneration", "native_runtime.go", "Draft{f, c.endpoint, i, c.records[i].generation}",
			"Draft{f, c.endpoint, i, c.records[0].generation}", "notified_generation"},
		{"WrongChunkBlock", "native_runtime.go", "block: c.active, generation: block.generation", "block: 0, generation: block.generation", "frame_capture"},
		{"WrongStreamGeneration", "byte_stream.go", "block: c.active, generation: b.generation", "block: c.active, generation: 0", "stream_capture"},
		{"LostLoanTicket", "native.go", "InputLoan{chunk: c, charge: charge}", "InputLoan{chunk: c, charge: Reservation{ledger: charge.ledger, slot: charge.slot}}", "issue_correct"},
		{"OverwriteHeldPrefix", "native_input.go", "return b.data[b.end:], nil", "return b.data[0:], nil", "writable_suffix"},
		{"WrongFreeHead", "assembly.go", "i := c.messageFree", "i := c.record", "takes_message_head"},
		{"BorrowAfterStop", "native.go", outputClosed, "c == nil || c.outputEnd || f.runtime.isStopping()", "output_guard_refines"},
		{"BorrowAfterShutdownRequest", "native.go", outputClosed, "c == nil || c.outputEnd || !e.owner.slots[e.slot].life.live()", "output_guard_refines"},
		{"BorrowAfterOutputEnd", "native.go", outputClosed, "c == nil || f.runtime.isStopping() || !e.owner.slots[e.slot].life.live()", "output_guard_refines"},
		{"BorrowBeforeLookupCheck", "native.go", outputClosed, "c.outputEnd || c == nil || f.runtime.isStopping() || !e.owner.slots[e.slot].life.live()", "output_guard_refines"},
		{"KeepChunkPin", "native.go", "block.loans--", "block.loans++", "unpin_correct"},
		{"ReverseChunkBooking", "native.go", "state.loans++", "state.loans--", "pin_correct"},
		{"DoubleChunkWaiter", "native.go", "reserve(c.endpoint, Resources{Waiters: 1}, false)", "reserve(c.endpoint, Resources{Waiters: 2}, false)", "charge_correct"},
		{"ForgetChunkGeneration", "native.go", "!x.live || x.generation != l.charge.generation", "!x.live", "return_guards"},
		{"SkipOtherBlocks", "native_input.go", "c.inputs[i].loans == 0 && c.inputs[i].generation != ^uint64(0)", "false", "rotation_guards"},
		{"KeepSettledBacking", "native_runtime.go", "c.settled && c.loans == 0 && c.inputCharge.ledger != nil", "false", "backing_guard"},
		{"ReprepareInput", "native_input.go", "if c.state.receiving == inputIdle", "if c.state.receiving != inputInFlight", "offer_exact"},
		{"PostedPrepared", "runtime.go", "s != nil && s.receiving == inputInFlight", "s != nil && s.receiving != inputIdle", "offer_exact"},
		{"HidePostedRead", "runtime.go", "state.receiving = inputInFlight", "state.receiving = inputPrepared", "target_held"},
		{"DiscardedCursor", "native_input.go", "start := b.end", "start := c.cursor", "receive_fields"},
		{"LostReceiveOffset", "native_input.go", "b.end = start + count", "b.end = count", "receive_fields"},
		{"WideReceiveView", "native_input.go", "b.data[start:end:end]", "b.data[start:end]", "receive_capacity"},
		{"StationaryDecoder", "native_runtime.go", "c.cursor += n", "c.cursor += 0", "decode_advance"},
		{"HeaderInPayload", "assembly.go", "start += consumed - len(chunk.Data)", "start += 0", "stored_payload"},
		{"ShortCoalescedSpan", "assembly.go", "m.spans[m.count-1].end = end", "m.spans[m.count-1].end = start", "merged_end"},
		{"AlignedPayloadOnly", "assembly.go", "length+iobuf.BufferSizeMedium-2", "length-1", "span_bound_correct"},
		{"ShortInputArena", "native.go", "minimum := o.Messages * spans", "minimum := o.Messages*spans - 1", "arena_correct"},
		{"ShortSpanArray", "assembly.go", "[3]inputSpan", "[2]inputSpan", "metadata_fits"},
		{"PayloadOnlyCallback", "native_runtime.go", "fn != nil && (chunk.Begin || chunk.End || len(chunk.Data) > 0)", "fn != nil && len(chunk.Data) > 0", "owner_dispatch"},
		{"DispatchRejectedChunk", "native_runtime.go", "if err != nil && err != framer.ErrMore {", "if err != nil && err != framer.ErrMore && false {", "owner_dispatch"},
		{"ShortWideMarker", "framer/decoder.go", "d.width = MaxHeaderSize", "d.width = 3", "marker_profile"},
		{"ForgetDeclaredDebt", "framer/decoder.go", "d.remaining = d.length", "d.remaining = 0", "live_correct"},
		{"RemainingAsLength", "framer/decoder.go", "chunk.Length = d.length", "chunk.Length = d.remaining", "chunk_length_correct"},
		{"SkipHeaderProgress", "framer/decoder.go", "d.read += uint8(n)\n\t\tconsumed += n", "d.read += uint8(n)\n\t\tconsumed += 0", "header_correct"},
		{"AcceptShortHeader", "framer/decoder.go", "return consumed, Chunk{}, ErrMore", "return consumed, Chunk{}, nil", "header_exits"},
		{"IgnoreSizeLimit", "framer/decoder.go", "if d.limit != 0 && d.length > d.limit {", "if false && d.length > d.limit {", "live_correct"},
		{"WideCodecPayload", "framer/decoder.go", "src[consumed : consumed+n : consumed+n]", "src[consumed : consumed+n]", "body_correct"},
		{"ConsumeNextFrame", "framer/decoder.go", "consumed += n\n\td.remaining -=", "consumed += len(src)-consumed\n\td.remaining -=", "body_correct"},
		{"DiscardPayloadDebt", "framer/decoder.go", "d.remaining -= uint64(n)", "d.remaining -= d.remaining", "body_correct"},
	}
	for _, field := range []struct{ name, before, after, theorem string }{
		{"EraseSendOpcode", "e.opcode = sqeCtx.Op()", "e.opcode = 0", "send_opcode"},
		{"EraseSendFD", "e.fd = sqeCtx.FD()", "e.fd = 0", "send_descriptor"},
		{"ShiftSendAddress", "e.addr = addr", "e.addr = addr + 1", "send_address"},
		{"ShortSendCount", "e.len = uint32(n)", "e.len = uint32(n - 1)", "send_count"},
	} {
		controls = append(controls, receiptControl{field.name, "uring/io_uring_linux.go", fill6Stores,
			strings.Replace(fill6Stores, field.before, field.after, 1), field.theorem})
	}
	for _, c := range controls {
		checkReceiptControl(source, proofs, out, hashes, c, codec, candidate)
	}
}

// Import only the byte-identical prefix already checked for the candidate.
// Stop early only at a subsequent declaration. An unindented continuation
// such as "where" still belongs to the theorem and must reach Lean.
func controlProgram(candidate, sections []string, verdict string) (program string, first, last int) {
	marker := "\ntheorem " + verdict + " "
	shared := 0
	for i, section := range sections {
		before, after, found := strings.Cut(section, marker)
		if !found {
			if shared == i && section == candidate[i] {
				shared++
			}
			continue
		}
		prefix := receiptImport(shared) + strings.Join(sections[shared:i], "")
		first = strings.Count(prefix, "\n") + strings.Count(before, "\n") + 2
		last = first
		_, body, _ := strings.Cut(after, "\n")
		line := first
		for body != "" {
			row, rest, _ := strings.Cut(body, "\n")
			line++
			if strings.TrimSpace(row) != "" {
				if row[0] != ' ' && row[0] != '\t' {
					if strings.HasPrefix(row, "theorem ") || strings.HasPrefix(row, "def ") {
						section = section[:len(section)-len(body)]
					}
					break
				}
				last = line
			}
			body = rest
		}
		return prefix + section, first, last
	}
	panic("missing adverse theorem: " + verdict)
}

func checkReceiptControl(source, proofs, out string, hashes map[string]string, c receiptControl, codec codecInput, candidate []string) {
	dir, err := os.MkdirTemp("", "urex-receipt-control-")
	must(err)
	defer os.RemoveAll(dir)
	changed := maps.Clone(hashes)
	files := map[string]string{"framer/decoder.go": codec.path}
	dep, file, imported := strings.Cut(c.file, "/")
	if dep == "uring" {
		files[c.file] = filepath.Join(codec.ringDir, file)
	}
	for _, name := range receiptFiles {
		files[name] = filepath.Join(source, name)
	}
	for _, name := range framedFiles {
		files[name] = filepath.Join(source, name)
	}
	for name, path := range files {
		b, err := os.ReadFile(path)
		must(err)
		key := "urex/" + name
		if name == "framer/decoder.go" {
			key = name
		} else if strings.HasPrefix(name, "uring/") {
			key = "imports/" + uringPath + "/" + file
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != hashes[key] {
			panic("changed source during receipt control: " + name)
		}
		if name == c.file {
			if bytes.Count(b, []byte(c.before)) != 1 {
				panic("missing unique receipt control site: " + c.name)
			}
			b = bytes.Replace(b, []byte(c.before), []byte(c.after), 1)
			changed[key] = fmt.Sprintf("%x", sha256.Sum256(b))
		}
		local := filepath.Join(dir, name)
		must(os.MkdirAll(filepath.Dir(local), 0700))
		must(os.WriteFile(local, b, 0600))
		if name == "framer/decoder.go" {
			codec.data = b
		}
	}
	args := []string{"build", "-mod=readonly", "-buildvcs=false"}
	var modfile string
	if imported {
		version := codec.version
		if dep == "uring" {
			version = codec.ringVersion
		}
		modfile = dependencyControlModule(source, dir, c.file, files[c.file], version)
		args = append(args, "-modfile", modfile)
	} else {
		overlay := filepath.Join(dir, "overlay.json")
		writeJSON(overlay, map[string]any{"Replace": map[string]string{files[c.file]: filepath.Join(dir, c.file)}})
		args = append(args, "-overlay", overlay)
	}
	buildOut, buildErr, status := run(source, "go", append(args, "-o", filepath.Join(dir, "urex.a"), ".")...)
	must(os.WriteFile(filepath.Join(out, c.name+"-go.txt"), append(buildOut, buildErr...), 0600))
	if status != 0 {
		panic(c.name + ": changed Go package failed to compile")
	}
	if imported {
		// Resolve the selected methods against the compiled replacement.
		codec, err = compiledCodec(source, map[string]string{}, changed, modfile)
		must(err)
	}
	receipt, err := receiptSource(dir, changed)
	must(err)
	framed, err := framedSource(dir, changed)
	must(err)
	decoder, err := codecSource(codec.data)
	must(err)
	program, first, last := controlProgram(candidate, receiptSections(receipt, framed, decoder, codec), c.verdict)
	path := filepath.Join(out, c.name+".lean")
	must(os.WriteFile(path, []byte(program), 0600))
	stdout, stderr, exit := runReceiptLean(proofs, out, path)
	log := append(stdout, stderr...)
	must(os.WriteFile(filepath.Join(out, c.name+"-lean.txt"), log, 0600))
	if !rejectsControl(path, first, last, exit, string(log)) {
		panic("expected Lean proof failure at " + c.verdict + " in " + c.name)
	}
	fmt.Printf("%s: expected Lean rejection of %s\n", c.name, c.verdict)
}

// Match proof diagnostics from the pinned Lean toolchain at the named theorem.
func rejectsControl(path string, first, last, exit int, log string) bool {
	if exit != 1 {
		return false
	}
	for line := first; line <= last; line++ {
		prefix := fmt.Sprintf("%s:%d:", path, line)
		for row := range strings.Lines(log) {
			if !strings.HasPrefix(row, prefix) {
				continue
			}
			column, message, ok := strings.Cut(row[len(prefix):], ": error: ")
			if !ok {
				continue
			}
			if _, err := strconv.ParseUint(column, 10, 64); err != nil {
				continue
			}
			switch strings.TrimSpace(message) {
			case "Tactic `decide` proved that the proposition", "Tactic `rfl` failed: The left-hand side",
				"unsolved goals", "omega could not prove the goal:", "Application type mismatch: The argument":
				return true
			}
		}
	}
	return false
}

// Go prohibits overlays inside the module cache. Compile urex with a private
// copy of its manifest that selects the altered dependency and its original
// sibling files, including internal packages.
func dependencyControlModule(source, dir, file, path, version string) string {
	dep := filepath.Dir(file)
	pkg := filepath.Join(dir, dep)
	original := filepath.Dir(path)
	entries, err := os.ReadDir(original)
	must(err)
	for _, e := range entries {
		name := e.Name()
		if name != filepath.Base(path) && !strings.HasPrefix(name, ".") {
			must(os.Symlink(filepath.Join(original, name), filepath.Join(pkg, name)))
		}
	}
	for _, ext := range []string{".mod", ".sum"} {
		b, err := os.ReadFile(filepath.Join(source, "go"+ext))
		if ext == ".sum" && os.IsNotExist(err) {
			continue
		}
		must(err)
		must(os.WriteFile(filepath.Join(dir, "control"+ext), b, 0600))
	}
	modfile := filepath.Join(dir, "control.mod")
	module := "code.hybscloud.com/" + dep
	if version != "" {
		module += "@" + version
	}
	_, diag, status := run(source, "go", "mod", "edit", "-modfile", modfile, "-replace", module+"="+pkg)
	if status != 0 {
		panic(fmt.Sprintf("prepare isolated %s control: %s", dep, diag))
	}
	return modfile
}
