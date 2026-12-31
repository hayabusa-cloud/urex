/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex
import Urex.MessagePath
import Urex.RecordPool
import Urex.Receive
import Urex.DecoderEndpoints
import Urex.DecoderMetadata
import Urex.ChunkLoans
import Urex.Callback
import Urex.Dispatch
import Urex.SendReport
import Urex.ConnectFailure
import Urex.RouteDeletion
import Urex.ClaimLifetime
import Urex.DescriptorBinding
import Urex.SendDispatch
import Urex.IssuedSend
import Urex.SealedRecord
import Urex.WaitingSend
import Urex.TokenPairing
import Urex.CallbackAdmission
import Urex.CancelCapacity
import Urex.PolledLedger
import Urex.MixedPoll
import Urex.PacketRetry
import Urex.GrantHistory
import Urex.QueueWitness
import Urex.Preparation
import Urex.OutputIssue
import Urex.WirePrefix
import Urex.ShutdownReceipt
import Urex.PumpAdmission
import Urex.ReceiptService
import Urex.PumpCycle
import Urex.SendOperand
import Urex.OutputMemory
import Urex.DraftView
import Urex.DirectionalAdmission
import Urex.Packing
import Urex.Interest
import Urex.InterestIndex
import Urex.InterestObservers
import Urex.InterestWire
import Urex.InterestRecovery
import Urex.InterestRevision
import Urex.InterestParts
import Urex.InterestSendParts
import Urex.InterestReports
import Urex.InterestReceiptBounds
import Urex.InterestDisclosure
import Urex.InterestService
import Urex.InterestCutService
import Urex.Room
import Urex.Registration
import Urex.Placement
import Urex.SessionRead
import Urex.ProtocolTurn
import Lean

open Lean Elab Command in
run_cmd do
  let environment ← getEnv
  let required := #[`Urex.Capacity.vector_reserve, `Urex.Retention.prefix_immutable,
    `Urex.SessionRead.deliver_iff, `Urex.SessionRead.matching_only, `Urex.SessionRead.coalesce_iff,
    `Urex.SessionRead.delay_permit_iff,
    `Urex.ProtocolTurn.uniform,
    `Urex.Room.split_guard_iff, `Urex.Room.flatten_guards,
    `Urex.Room.Handoff.exact_iff, `Urex.Room.Handoff.least_observation,
    `Urex.Room.Cleanup.repeat_iff, `Urex.Room.Cleanup.reuse_iff,
    `Urex.Room.Delivery.retention_iff,
    `Urex.Room.Registration.once_iff, `Urex.Room.Registration.overlap,
    `Urex.Registration.revision_iff, `Urex.Registration.publish, `Urex.Registration.distinguish,
    `Urex.Registration.Traversal.Walk.unique, `Urex.Registration.Traversal.Walk.project,
    `Urex.Registration.Ownership.future_iff, `Urex.Registration.Ownership.pairs_iff,
    `Urex.Registration.Ownership.one_insufficient, `Urex.Registration.Ownership.merge_iff,
    `Urex.Registration.Diagnostic.probes_iff, `Urex.Registration.Diagnostic.four_iff,
    `Urex.Registration.Diagnostic.same_grants, `Urex.Registration.Diagnostic.three_insufficient,
    `Urex.Room.Accept.marked_exact_iff, `Urex.Room.Accept.exact_iff, `Urex.Room.Accept.minimum,
    `Urex.Room.Accept.future_iff, `Urex.Room.Accept.sharing_iff, `Urex.Room.Accept.same_future_iff,
    `Urex.Room.Fanout.exact_iff, `Urex.Room.Fanout.minimum, `Urex.Room.Fanout.regroup,
    `Urex.Room.Borrow.exists_iff, `Urex.Room.Borrow.alive_iff,
    `Urex.Room.guard_link_order, `Urex.Room.guard_rank_optimal,
    `Urex.Room.guard_key_capacity, `Urex.Room.guard_key_write,
    `Urex.Room.guard_projection_iff, `Urex.Room.guard_shift_forced,
    `Urex.Room.guard_rows_iff, `Urex.Room.guard_cut_iff, `Urex.Room.guard_row_read,
    `Urex.Room.minimum_cells, `Urex.Room.minimum_shared,
    `Urex.Room.common_extend, `Urex.Room.constructor_chain, `Urex.Room.constructor_snapshot_iff,
    `Urex.Room.aliases, `Urex.Room.alias_checks_iff, `Urex.Room.alias_check_needed,
    `Urex.Room.code_index_iff, `Urex.Room.shortest_page, `Urex.Room.ranked_slot_iff,
    `Urex.Room.placement_iff, `Urex.Room.alias_targets, `Urex.Room.path_ranks_iff,
    `Urex.Room.path_suffix_iff, `Urex.Room.path_window_iff,
    `Urex.Room.owner_interval_iff, `Urex.Room.prefix_checks_iff,
    `Urex.Room.promotion_iff,
    `Urex.Room.paired_step, `Urex.Room.exclusive,
    `Urex.Room.room_first_iff, `Urex.Room.grant_prefix_iff,
    `Urex.Room.binding_iff, `Urex.Room.bound_operation,
    `Urex.Room.shallow_grant_iff, `Urex.Room.shallow_cost_iff,
    `Urex.Room.ranked_choice, `Urex.Room.ranked_prefix_iff,
    `Urex.Room.limited_ranked, `Urex.Room.cost_observation_iff, `Urex.Room.final_price_iff,
    `Urex.Room.seat_path_iff, `Urex.Room.seat_storage, `Urex.Room.seat_flip_iff,
    `Urex.Room.replay,
    `Urex.Room.overlap_bound_iff, `Urex.Room.retry_handoff_iff, `Urex.Room.waiting_summary_iff,
    `Urex.Room.replay_capacity_iff, `Urex.Room.leave_width,
    `Urex.Room.successor_width, `Urex.Room.exchange_fields_iff,
    `Urex.Room.expand_turn, `Urex.Room.expand_eq_iff, `Urex.Room.expand_other,
    `Urex.Room.view_tests_iff,
    `Urex.Room.departures, `Urex.Room.patchRow_iff, `Urex.Room.seat_step_iff,
    `Urex.Room.seat_summary_iff, `Urex.Room.check_order_iff,
    `Urex.Room.target_words_iff, `Urex.Room.target_rank,
    `Urex.Room.leave_iff,
    `Urex.Room.leave_step_iff, `Urex.Room.undo_boundary_iff, `Urex.Room.row_retained,
    `Urex.Room.replay_window_iff,
    `Urex.Room.signals_iff, `Urex.Room.arrival_order_iff,
    `Urex.Room.ticket_iff, `Urex.Room.ticket_space,
    `Urex.Room.ticket_labels_iff, `Urex.Room.ticket_capacity_iff,
    `Urex.Room.drain_iff, `Urex.Room.admission,
    `Urex.Room.bypass_iff, `Urex.Room.offer_bound, `Urex.Room.pass_iff,
    `Urex.Room.wake_labels_iff, `Urex.Room.wake_cycle, `Urex.Room.refusal_run_iff,
    `Urex.Interest.spatial_envelope_iff, `Urex.Interest.checkpoint_iff, `Urex.Interest.projection_exact,
    `Urex.Interest.Index.prune_exact, `Urex.Interest.Index.first_prune_minimal,
    `Urex.Interest.Index.suffix_repair_iff, `Urex.Interest.Index.suffix_repair,
    `Urex.Interest.resolve_iff, `Urex.Interest.captures_on_iff, `Urex.Interest.captures_iff,
    `Urex.Interest.unpublished, `Urex.Interest.published_cut, `Urex.Interest.stale_after_gap,
    `Urex.Interest.image_writes, `Urex.Interest.read_prefixes_iff,
    `Urex.Interest.edit_preserves_revision, `Urex.Interest.recovery_baseline_iff,
    `Urex.Interest.Observers.published_reads_iff, `Urex.Interest.Observers.same_query_iff,
    `Urex.Interest.Observers.all_pairs_iff, `Urex.Interest.Observers.change_spacing_iff,
    `Urex.Interest.Wire.decode_encode, `Urex.Interest.Wire.packet_iff, `Urex.Interest.Wire.split_prefix,
    `Urex.Interest.Wire.fragment_extent_iff, `Urex.Interest.Wire.extent_prefix_ambiguous,
    `Urex.Interest.Wire.marker_iff, `Urex.Interest.Wire.reset_at_end_iff,
    `Urex.Interest.Wire.recovery_checkpoint_iff, `Urex.Interest.Wire.no_prefix_marker,
    `Urex.Interest.Wire.marker_partitions, `Urex.Interest.Wire.same_recovery_fields,
    `Urex.Interest.Wire.marker_experiments_iff, `Urex.Interest.Wire.two_markers_necessary,
    `Urex.Interest.Wire.Revision.attainable,
    `Urex.Interest.Wire.Revision.covered, `Urex.Interest.Wire.Revision.distinguished,
    `Urex.Interest.Wire.Revision.final_floor, `Urex.Interest.Wire.Revision.state_count,
    `Urex.Interest.Wire.Revision.revision_bits_iff,
    `Urex.Interest.Parts.wire_span_iff, `Urex.Interest.Parts.split_span,
    `Urex.Interest.Parts.attainable, `Urex.Interest.Parts.covered, `Urex.Interest.Parts.probe_iff,
    `Urex.Interest.Parts.mem_choices, `Urex.Interest.Parts.choices_distinct,
    `Urex.Interest.Parts.class_count, `Urex.Interest.Parts.summary_bound,
    `Urex.Interest.Wire.SendParts.empty_ledger, `Urex.Interest.Wire.SendParts.cursor_iff,
    `Urex.Interest.Wire.SendParts.restart_capacity_iff, `Urex.Interest.Wire.SendParts.wire_capacity_iff,
    `Urex.Interest.Wire.Service.project_grants, `Urex.Interest.Wire.Service.visits_budget, `Urex.Interest.Wire.Service.due,
    `Urex.Interest.Wire.Service.attainable, `Urex.Interest.Wire.Service.frame_admission, `Urex.Interest.Wire.Service.value_due,
    `Urex.Interest.Wire.Service.competition_due, `Urex.Interest.Wire.Service.competition_attainable,
    `Urex.Interest.Wire.Service.poll_rotation_starves, `Urex.Interest.Wire.Service.full_windows_iff,
    `Urex.Interest.Wire.Service.independent_credit_cycle, `Urex.Interest.Wire.Service.reachable_order,
    `Urex.Interest.Wire.Service.pair_choices_exact, `Urex.Interest.Wire.Service.observable_orders,
    `Urex.Interest.Wire.CutService.sweep_order, `Urex.Interest.Wire.CutService.checkpoint_due,
    `Urex.Interest.Wire.CutService.attainable, `Urex.Interest.Wire.CutService.unrestricted_budget,
    `Urex.Interest.Wire.CutService.successor_budget,
    `Urex.Interest.Wire.CutService.ordered_budget, `Urex.Interest.Wire.CutService.prefix_budget,
    `Urex.Interest.Wire.Reports.possible_iff, `Urex.Interest.Wire.Reports.certain_iff,
    `Urex.Interest.Wire.Reports.binding_certain_iff,
    `Urex.Interest.Wire.Reports.position_report_exact, `Urex.Interest.Wire.Reports.repeated_reachable,
    `Urex.Interest.Wire.Reports.revision_report, `Urex.Interest.Wire.Reports.tag_capacity_iff,
    `Urex.Interest.Wire.Reports.history_tag_capacity_iff, `Urex.Interest.Wire.Reports.generation_bits,
    `Urex.Interest.Wire.Reports.Receipts.native_count, `Urex.Interest.Wire.Reports.Receipts.stopped_offset,
    `Urex.Interest.Wire.Reports.Receipts.fits_iff,
    `Urex.Interest.Wire.Reports.Receipts.publication_range, `Urex.Interest.Wire.Reports.Receipts.binding_bound,
    `Urex.Interest.Disclosure.checkpoint_requires, `Urex.Interest.Disclosure.summary_iff,
    `Urex.Interest.Disclosure.unchanged_witness, `Urex.Interest.Disclosure.still_publish_iff,
    `Urex.Interest.Disclosure.withdraw_iff, `Urex.Interest.Disclosure.lastUse_exits,
    `Urex.Interest.Disclosure.replay_iff, `Urex.Interest.Disclosure.replay_summary_iff,
    `Urex.Interest.Disclosure.replay_prefix_iff,
    `Urex.PacketRetry.equivalent_iff, `Urex.PacketRetry.realize, `Urex.PacketRetry.no_shared_gate,
    `Urex.GrantHistory.schedule_iff, `Urex.GrantHistory.attainable, `Urex.GrantHistory.minimum,
    `Urex.GrantHistory.fits_budget, `Urex.GrantHistory.alternating_kinds,
    `Urex.GrantHistory.history_gap, `Urex.GrantHistory.same_continuations,
    `Urex.GrantHistory.scoped_names, `Urex.GrantHistory.packet_recoveries,
    `Urex.SendOperand.protects_iff, `Urex.SendOperand.observation_iff,
    `Urex.SendOperand.live_footprint, `Urex.SendOperand.frame_count, `Urex.SendOperand.frame_byte,
    `Urex.SendOperand.frame_reads_iff,
    `Urex.SendOperand.timed_reads_iff, `Urex.SendOperand.snapshot_gap, `Urex.SendOperand.realizable_iff,
    `Urex.SendOperand.missing_bytes, `Urex.SendOperand.recovery_bound,
    `Urex.Receive.observation_iff, `Urex.Receive.probes_iff, `Urex.Receive.single_probe_iff,
    `Urex.Receive.Pending.stable, `Urex.Receive.Pending.completed,
    `Urex.Receive.advance_prefix, `Urex.Receive.after_prefix, `Urex.Receive.payload_within, `Urex.Receive.coalesce_prefix,
    `Urex.Decoder.header_fits, `Urex.Decoder.body_bounds, `Urex.Decoder.piece_origin,
    `Urex.Packing.least_uniform, `Urex.Packing.envelope_one, `Urex.Packing.at_boundary,
    `Urex.Packing.arena_room, `Urex.Packing.writable_block, `Urex.Packing.padding_saturation, `Urex.Packing.disjoint_wire,
    `Urex.Packing.cell_upper, `Urex.Packing.cell_saturation, `Urex.Packing.seven_byte_separation,
    `Urex.Retention.packing_bound, `Urex.Retention.completion_capacity,
    `Urex.Lifetime.target_blocks_reuse, `Urex.Trace.simulation,
    `Urex.Progress.components, `Urex.Progress.recurring,
    `Urex.Progress.response_transport, `Urex.Service.cyclic_visit,
    `Urex.Workflow.run_lowering, `Urex.Workflow.cost_lowering,
    `Urex.Workflow.MessagePath.source_branch, `Urex.Workflow.MessagePath.source_build,
    `Urex.Workflow.MessagePath.walk_covers, `Urex.Workflow.MessagePath.classify_iff,
    `Urex.Workflow.MessagePath.same_class_iff,
    `Urex.Dispatch.body_returns, `Urex.Dispatch.notification_return,
    `Urex.Dispatch.stack_word, `Urex.Dispatch.return_code_iff, `Urex.Dispatch.stack_code_iff,
    `Urex.Dispatch.last_claim_cut,
    `Urex.SendReport.complement, `Urex.SendReport.unique_return, `Urex.SendReport.move_iff,
    `Urex.SendReport.projection_iff, `Urex.SendReport.preorder,
    `Urex.SendReport.tally_exact, `Urex.SendReport.count_observable_iff,
    `Urex.SendReport.Written.exactly_one, `Urex.SendReport.Written.same_future_iff,
    `Urex.SendReport.Written.cut_iff,
    `Urex.ConnectFailure.one_report_complete, `Urex.ConnectFailure.publication_commutes,
    `Urex.ConnectFailure.refusal_persists,
    `Urex.Receipt.Reclaim.from_empty, `Urex.Receipt.Reclaim.last_blocker, `Urex.Receipt.Reclaim.delivery_order,
    `Urex.Receipt.Reclaim.finite_observations, `Urex.Receipt.Reclaim.distinction_budget,
    `Urex.Receipt.Reclaim.observed_run, `Urex.Receipt.Reclaim.Pairing.build_pairs,
    `Urex.Receipt.Reclaim.return_shape, `Urex.Receipt.Reclaim.Callback.same_codes,
    `Urex.CancelCapacity.exact, `Urex.CancelCapacity.optimal,
    `Urex.CancelCapacity.Reserve.exact, `Urex.CancelCapacity.Reserve.optimal,
    `Urex.CancelCapacity.Reserve.independent, `Urex.CancelCapacity.Reserve.optimal_iff,
    `Urex.CancelCapacity.Reserve.observation_iff, `Urex.CancelCapacity.Reserve.refusal_iff,
    `Urex.MixedPoll.residual_fills, `Urex.MixedPoll.exclusive, `Urex.MixedPoll.least_slots,
    `Urex.MixedPoll.live_cells, `Urex.MixedPoll.shared_write,
    `Urex.CancelCapacity.direct_rounds, `Urex.CancelCapacity.empty_ledger,
    `Urex.PolledRetention.attainable_iff, `Urex.PolledRetention.named_cut_iff,
    `Urex.PolledRetention.maximum_exists,
    `Urex.PolledRetention.retained_upper, `Urex.PolledRetention.worst_order,
    `Urex.PolledRetention.Ledger.from_empty, `Urex.PolledRetention.Ledger.live_row,
    `Urex.PolledRetention.Ledger.mem_keys, `Urex.PolledRetention.Ledger.keys_empty,
    `Urex.PolledRetention.Ledger.worst_replay,
    `Urex.Receipt.Reclaim.Callback.two_probes, `Urex.Receipt.Reclaim.Callback.continuation_iff,
    `Urex.Receipt.Reclaim.Pairing.same_decision,
    `Urex.Receipt.Reclaim.Pairing.identification_lower, `Urex.Receipt.Reclaim.Pairing.identification_upper,
    `Urex.RouteTable.Admission.search_terminates, `Urex.RouteTable.Admission.unique_slot,
    `Urex.RouteTable.Admission.store_lookup, `Urex.RouteTable.Admission.count_store,
    `Urex.RouteTable.Admission.framed_capacity, `Urex.RouteTable.Admission.from_constructor,
    `Urex.RouteTable.Deletion.erase_refines, `Urex.RouteTable.Deletion.termination_iff,
    `Urex.RouteTable.Deletion.from_empty,
    `Urex.Receipt.Ledger.Lifetime.rank_trace, `Urex.Receipt.Ledger.Lifetime.valid_through,
    `Urex.Receipt.Ledger.Lifetime.spent_forever, `Urex.Receipt.Ledger.Lifetime.distinct_grants,
    `Urex.Receipt.Ledger.Lifetime.replay_checked,
    `Urex.RouteTable.Array.next_slot, `Urex.RouteTable.Array.image_write,
    `Urex.RouteTable.Array.ring_view, `Urex.RouteTable.Array.physical_erase,
    `Urex.RouteTable.crossing, `Urex.RouteTable.erase_lookup, `Urex.RouteTable.erase_count,
    `Urex.RouteTable.sweep_all, `Urex.RouteTable.erase_discharges, `Urex.RouteTable.discharge_frame,
    `Urex.RouteTable.settlement_of_erase, `Urex.RouteTable.settlement_annotate, `Urex.RouteTable.delivery_once,
    `Urex.RouteTable.delivery_gate, `Urex.RouteTable.same_futures,
    `Urex.Workflow.accepted_debt_survives_stop, `Urex.Workflow.step_view_iff_run_view,
    `Urex.Workflow.cleanup_trace_eq_iff, `Urex.Workflow.cleanup_finishes_iff,
    `Urex.Workflow.cleanup_at_pc_iff, `Urex.Workflow.cleanup_partition_iff,
    `Urex.Workflow.receipt_cleanup_pending, `Urex.Workflow.receipt_cleanup_first_ready,
    `Urex.Composition.joint, `Urex.Receipt.issued_at, `Urex.Receipt.lookup_refines,
    `Urex.Receipt.methods_refine, `Urex.Receipt.matching_slot, `Urex.Receipt.selected_return_cut,
    `Urex.Receipt.Ledger.provision_balanced, `Urex.Receipt.Ledger.book_balanced,
    `Urex.Receipt.Ledger.debit_balanced, `Urex.Receipt.Ledger.return_once,
    `Urex.Receipt.Ledger.selected_return_debits, `Urex.Receipt.Ledger.kept_debit_wrong,
    `Urex.Receipt.Ledger.reachable_balanced, `Urex.Receipt.Ledger.issued_return_debits,
    `Urex.Receipt.Ledger.provision_pool, `Urex.Receipt.Ledger.allocator_facts, `Urex.Receipt.Ledger.refunded_booking,
    `Urex.Receipt.Framed.prepare_charges, `Urex.Receipt.Framed.workflow_prefix, `Urex.Receipt.Framed.payload_extent,
    `Urex.Receipt.Framed.stopped_observations, `Urex.Receipt.Framed.completed_prefix, `Urex.Receipt.Framed.route_lifetime,
    `Urex.Receipt.Framed.early_reuse_wrong, `Urex.Receipt.Framed.wrong_sibling, `Urex.Receipt.Framed.finalizer_after_debit,
    `Urex.Receipt.Framed.replay_state, `Urex.Receipt.Framed.stop_settlement_notices, `Urex.Receipt.Framed.routed_returns, `Urex.Receipt.Framed.backing_at_cut, `Urex.Receipt.Framed.stale_after_rebook,
    `Urex.Receipt.Framed.handoff_retirement, `Urex.Receipt.Framed.retirement_under_service,
    `Urex.Receipt.Custody.return_field,
    `Urex.Receipt.Custody.message_consistent, `Urex.Receipt.Custody.tail_consistent,
    `Urex.Receipt.Custody.message_preserves_output, `Urex.Receipt.Custody.finalizer_cut,
    `Urex.Receipt.Custody.other_live_ticket_fails, `Urex.Receipt.Close.close_iff,
    `Urex.Receipt.Close.after_target, `Urex.Receipt.Close.dropped_cancel_closes,
    `Urex.Receipt.Close.target_first, `Urex.Receipt.Close.control_first, `Urex.Receipt.Close.reused_control,
    `Urex.Receipt.Custody.initialized_schedule, `Urex.Receipt.Custody.held_across_schedule,
    `Urex.Receipt.Pump.refused_continues, `Urex.Receipt.Pump.fault_leaves_turn,
    `Urex.Receipt.Pump.post_decode_stop, `Urex.Receipt.Pump.send_after_recv_pressure,
    `Urex.Receipt.Pump.Admission.send_missed_iff, `Urex.Receipt.Pump.Admission.window_miss_iff,
    `Urex.Receipt.Pump.Admission.observation_iff,
    `Urex.Receipt.Pump.Admission.slot_miss_iff, `Urex.Receipt.Pump.Admission.one_resident,
    `Urex.Receipt.Service.full_target, `Urex.Receipt.Service.short_target, `Urex.Receipt.Service.window_iff,
    `Urex.Receipt.Service.guaranteed_iff,
    `Urex.Receipt.Pump.Rotation.cyclic, `Urex.Receipt.Pump.Rotation.restart_optimal,
    `Urex.Receipt.Pump.Rotation.fold_scan,
    `Urex.Receipt.Pump.Rotation.fold_first, `Urex.Receipt.Pump.Rotation.possible_iff,
    `Urex.Receipt.Pump.Rotation.writer_cut, `Urex.Receipt.Pump.Rotation.guaranteed_iff,
    `Urex.Receipt.Pump.Rotation.Reader.missed_iff, `Urex.Receipt.Pump.Rotation.Reader.reads_only,
    `Urex.Receipt.Pump.Rotation.Reader.window_iff, `Urex.Receipt.Pump.Rotation.Reader.pinned,
    `Urex.Receipt.Pump.Rotation.Reader.mixed_step, `Urex.Receipt.Pump.Rotation.Reader.mixed_iff,
    `Urex.Receipt.Pump.Rotation.Reader.constant_iff,
    `Urex.Receipt.Pump.Cycle.positions, `Urex.Receipt.Pump.Cycle.covers,
    `Urex.Receipt.Pump.Cycle.separate_position, `Urex.Receipt.Pump.Cycle.project_valid,
    `Urex.Receipt.Pump.Cycle.project_scan, `Urex.Receipt.Pump.Cycle.project_sweep,
    `Urex.Receipt.Pump.Cycle.segment_eq, `Urex.Receipt.Pump.Cycle.pair,
    `Urex.Receipt.Pump.Cycle.pair_record, `Urex.Receipt.Pump.Cycle.window_iff,
    `Urex.Receipt.Pump.Cycle.grants_iff, `Urex.Receipt.Pump.Cycle.Input.mixed_iff,
    `Urex.Receipt.Pump.Cycle.Input.cumulative,
    `Urex.Receipt.Pump.Cycle.Input.fits_iff, `Urex.Receipt.Pump.Cycle.Input.any_start_iff,
    `Urex.Receipt.Execution.entry_stable, `Urex.Receipt.Execution.every_prefix,
    `Urex.Receipt.Execution.gates_close, `Urex.Receipt.Execution.pending_receipt,
    `Urex.Receipt.Execution.eligible_receipt, `Urex.Receipt.Execution.stale_receipt,
    `Urex.Receipt.Execution.refused_bookings, `Urex.Receipt.Execution.stop_revokes,
    `Urex.Receipt.Execution.remains_closed,
    `Urex.Receipt.Execution.borrow_view, `Urex.Receipt.Execution.refused_borrow, `Urex.Receipt.Execution.end_output_cut,
    `Urex.Receipt.Execution.shutdown_trace, `Urex.Receipt.Execution.output_after_shutdown_request,
    `Urex.Receipt.Execution.shutdown_written_iff, `Urex.Receipt.Execution.lookup_order_observable,
    `Urex.Receipt.RecordPool.prepare, `Urex.Receipt.RecordPool.take_valid, `Urex.Receipt.RecordPool.put_valid,
    `Urex.Receipt.RecordPool.output_head_skips_message]
  let required := required ++ #[`Urex.Preparation.first_prepare, `Urex.Preparation.first_resident,
    `Urex.OutputIssue.issue_accounted, `Urex.OutputIssue.borrow_commit_enqueue, `Urex.OutputIssue.storage_iff,
    `Urex.OutputIssue.probe_count, `Urex.OutputIssue.same_observations_iff, `Urex.OutputIssue.possible_charges,
    `Urex.Preparation.control_refusal, `Urex.Preparation.repeat_iff, `Urex.Preparation.refusal_observations,
    `Urex.OutputBacking.History.partition, `Urex.OutputBacking.release_iff,
    `Urex.OutputBacking.distinct_records, `Urex.OutputBacking.pop_prefix, `Urex.OutputBacking.push_prefix,
    `Urex.OutputBacking.History.bounded, `Urex.OutputBacking.release_room, `Urex.OutputBacking.count_cannot_decide_isolation,
    `Urex.OutputBacking.visible_release_iff, `Urex.Retirement.Calls.backing, `Urex.Retirement.callbacks_agree_iff,
    `Urex.Retirement.marked_hidden, `Urex.Retirement.marked_maximal, `Urex.Retirement.maximal_observation,
    `Urex.Retirement.releaseQueue_other, `Urex.Retirement.Witness.callback_stacks]
  let required := required ++ #[`Urex.SendQueue.History.represents, `Urex.SendQueue.Represents.queued_iff,
    `Urex.SendQueue.Raw.inside, `Urex.SendQueue.Raw.disjoint,
    `Urex.SendQueue.Raw.retire, `Urex.SendQueue.Raw.stable_iff,
    `Urex.SendQueue.Raw.contiguous_iff, `Urex.SendQueue.Raw.short_write,
    `Urex.SendQueue.Raw.split_eq,
    `Urex.SendQueue.Raw.Retry.bound, `Urex.SendQueue.Raw.Retry.exact_wait,
    `Urex.SendQueue.Raw.Retry.withdrawal_iff, `Urex.SendQueue.Raw.Retry.order_iff,
    `Urex.SendQueue.Raw.Retry.swap_cut,
    `Urex.SendQueue.Raw.Service.reserved_reads_iff,
    `Urex.SendQueue.Raw.Service.reads_iff, `Urex.SendQueue.Raw.Service.one_read_iff,
    `Urex.SendQueue.Raw.Service.capacity, `Urex.SendQueue.Raw.Service.progress_iff,
    `Urex.SendQueue.Raw.Service.balance, `Urex.SendQueue.Raw.Service.event_bound,
    `Urex.SendQueue.free_order, `Urex.SendQueue.release_order_iff, `Urex.Retirement.drain_with_frame,
    `Urex.HostQueue.stop_cut, `Urex.HostQueue.repeat_has_no_notices, `Urex.HostQueue.settle_cut,
    `Urex.HostQueue.return_cuts, `Urex.HostQueue.history_cuts, `Urex.SendQueue.Witness.admissions,
    `Urex.SendQueue.Witness.observed_orders]
  let required := required ++ #[`Urex.MessagePins.release_prefix, `Urex.MessagePins.History.exact,
    `Urex.MessagePins.backing_cut, `Urex.MessagePins.ticket_cut, `Urex.MessagePins.same_cuts_iff,
    `Urex.Retirement.message_counts, `Urex.Retirement.returnTaken_accounted, `Urex.Retirement.message_ticket_iff,
    `Urex.Retirement.tryMessage_issued, `Urex.Retirement.message_alias, `Urex.Retirement.message_debit,
    `Urex.Retirement.message_backing, `Urex.Retirement.selectable_returns,
    `Urex.Retirement.Witness.messages_accounted, `Urex.Retirement.Witness.empty_ticket_after_backing]
  let required := required ++ #[`Urex.Decoder.header_copy_range, `Urex.Decoder.body_arithmetic_range,
    `Urex.Decoder.Visit.legal, `Urex.Decoder.Legal.one_later, `Urex.Decoder.Trace.reconstruct,
    `Urex.Decoder.ambiguous_iff, `Urex.Decoder.read_prefix_exact, `Urex.Decoder.Legal.before_empty, `Urex.Decoder.Trace.unambiguous_end,
    `Urex.Decoder.ambiguity_spectrum, `Urex.Decoder.boundary_ambiguity]
  let required := required ++ #[`Urex.Decoder.Endpoints.same_flags_iff, `Urex.Decoder.Endpoints.side_onto,
    `Urex.Decoder.Endpoints.coupled_capacity, `Urex.Decoder.Endpoints.finite_capacity, `Urex.Decoder.Endpoints.fresh_unresolved,
    `Urex.Decoder.Endpoints.tagged_frontiers, `Urex.Decoder.Endpoints.unrelated_delay]
  let required := required ++ #[`Urex.Decoder.Metadata.debt_before, `Urex.Decoder.Metadata.visit_laws,
    `Urex.Decoder.Metadata.Run.replay, `Urex.Decoder.Metadata.metadata_iff_debt, `Urex.Decoder.Metadata.Run.bounded,
    `Urex.Decoder.Metadata.two_octets, `Urex.Decoder.Metadata.three_byte_alphabet]
  let required := required ++ #[`Urex.ChunkLoans.History.exact, `Urex.ChunkLoans.block_free, `Urex.ChunkLoans.rotation_iff,
    `Urex.ChunkLoans.cyclic_members, `Urex.ChunkLoans.saturated_partition, `Urex.ChunkLoans.admission_iff_minimal,
    `Urex.ChunkLoans.partition_iff, `Urex.ChunkLoans.retain_cut, `Urex.ChunkLoans.return_cut]
  let required := required ++ #[`Urex.Callback.append, `Urex.Callback.stopped_suffix,
    `Urex.Callback.dispatch_eq, `Urex.Callback.residents_eq, `Urex.Callback.Writes.intact]
  let required := required ++ #[`Urex.Retirement.Calls.queued, `Urex.Retirement.Calls.accounted,
    `Urex.Retirement.drain_all, `Urex.Retirement.Witness.accounted, `Urex.Retirement.Witness.queued,
    `Urex.Retirement.Witness.self_return, `Urex.Retirement.Witness.successor_not_recoverable,
    `Urex.Retirement.Witness.waiter_refund]
  let required := required ++ #[`Urex.Residency.unique_at, `Urex.Residency.Later.monotone,
    `Urex.Residency.revoked_forever, `Urex.Residency.stale_return, `Urex.Residency.held_pins,
    `Urex.Residency.Admission.successes, `Urex.Residency.Admission.same_results_iff,
    `Urex.Residency.Admission.finite_observation, `Urex.Residency.Admission.callback_examples,
    `Urex.Residency.Directions.same_replies_iff, `Urex.Residency.Directions.shared_limit,
    `Urex.Residency.Directions.usable_slots]
  let required := required ++ #[`Urex.WirePrefix.funded_index, `Urex.WirePrefix.submitted_byte,
    `Urex.WirePrefix.routed_image, `Urex.WirePrefix.framed_prefix_iff,
    `Urex.WirePrefix.same_receipt_iff, `Urex.WirePrefix.zero_offsets,
    `Urex.DescriptorBinding.install_iff, `Urex.DescriptorBinding.Attached.siblings,
    `Urex.DescriptorBinding.publish, `Urex.DescriptorBinding.head_lifetime,
    `Urex.IssuedSend.Admission.funded, `Urex.IssuedSend.OwnerStep.preserves, `Urex.IssuedSend.Held.terminal,
    `Urex.IssuedSend.Admission.frame, `Urex.IssuedSend.Admission.capacity, `Urex.IssuedSend.OwnerStep.frame,
    `Urex.SealedRecord.sealed_interval, `Urex.SealedRecord.committed, `Urex.SealedRecord.read_other,
    `Urex.SealedRecord.borrow_change, `Urex.SealedRecord.commit_change, `Urex.SealedRecord.return_change,
    `Urex.SealedRecord.accept_change, `Urex.SealedRecord.finish_change, `Urex.SealedRecord.Step.change, `Urex.SealedRecord.returned_vacant,
    `Urex.WaitingSend.interval, `Urex.WaitingSend.head_iff, `Urex.WaitingSend.head_after, `Urex.WaitingSend.Step.borrow,
    `Urex.WaitingSend.Step.returns, `Urex.WaitingSend.Step.seal, `Urex.WaitingSend.permanent_predecessor,
    `Urex.WaitingSend.reaches_head,
    `Urex.OutputMemory.writes_disjoint, `Urex.OutputMemory.Stores.writes, `Urex.OutputMemory.Stores.subrange,
    `Urex.DraftView.footprint, `Urex.DraftView.writes_iff, `Urex.DraftView.write_payload,
    `Urex.DraftView.replay, `Urex.DraftView.frame_byte, `Urex.DraftView.same_prefix,
    `Urex.OutputMemory.sealed_through, `Urex.OutputMemory.slice_preserved, `Urex.OutputMemory.header_store_slice,
    `Urex.IssuedSend.StopPrefix.storage, `Urex.IssuedSend.stop_visits,
    `Urex.Receipt.Ledger.Lifetime.repaid, `Urex.Receipt.Ledger.Lifetime.available_iff,
    `Urex.Receipt.Ledger.Lifetime.admissions_equal_iff,
    `Urex.Receipt.Custody.CallerClaims.Call.physical, `Urex.Retirement.caller_rounds,
    `Urex.WirePrefix.Siblings.preserved, `Urex.WirePrefix.borrowed_prefix]
  for theoremName in required do
    unless (environment.find? theoremName).any (·.isTheorem) do
      throwError "Missing theorem: {theoremName}"
  let permitted := #[`propext, `Classical.choice, `Quot.sound]
  let mut count : Nat := 0
  for (theoremName, info) in environment.constants.toList do
    if (environment.getModuleIdxFor? theoremName).any
        (fun index => (`Urex).isPrefixOf environment.header.modules[index]!.module) then
      if let .axiomInfo _ := info then
        throwError "Local axiom: {theoremName}"
      if info.isTheorem then
        let dependencies ← collectAxioms theoremName
        for dependency in dependencies do
          unless permitted.contains dependency do
            throwError "Forbidden axiom {dependency} in {theoremName}"
        logInfo m!"{theoremName}: {dependencies}"
        count := count + 1
  if count == 0 then throwError "No theorems audited"
  logInfo m!"Audited {count} theorems"
