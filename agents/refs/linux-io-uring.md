# Linux io_uring

Sources: [`io_uring(7)`](https://man7.org/linux/man-pages/man7/io_uring.7.html), [`io_uring_cancelation(7)`](https://man7.org/linux/man-pages/man7/io_uring_cancelation.7.html), [`io_uring_multishot(7)`](https://man7.org/linux/man-pages/man7/io_uring_multishot.7.html), and [`io_uring_provided_buffers(7)`](https://man7.org/linux/man-pages/man7/io_uring_provided_buffers.7.html).

The kernel consumes entries from the submission queue and posts entries to the completion queue. A CQE carries `res`, flags and the `user_data` copied from its submission.

To settle a canceled target, observe the terminal CQE identifying the target itself.

Closing an fd, including through `IORING_OP_CLOSE`, does not cancel requests submitted against it. A cancellation request and its target each produce their own completion, and those completions may arrive in either order.

Closing the io_uring instance cancels pending requests, but that shutdown fact does not establish that user-space code consumed each target CQE before releasing request state.

## Multishot receives

Submit a multishot receive with length zero, `IOSQE_BUFFER_SELECT` and a buffer group. A nonnegative `res` gives the byte count. A negative `res` gives the negated errno. On either outcome, read the buffer ID only when `IORING_CQE_F_BUFFER` is set. In a `StreamCompletion`, check `HasValue` and `Value.HasBuffer` before using `Value.BufID`. ID zero is valid. `IORING_CQE_F_BUF_MORE` means the kernel can continue using the selected buffer.

The multishot route stays live only while the CQE carries `IORING_CQE_F_MORE`. Check that flag independently of which buffer the kernel selected or how much of it remains.

Use `user_data` to look up the token’s route. `ReceiveMultiShotOp` uses kernel buffer selection. Check `CQEResult` for the selected slot even on failure. During retirement, stop submitting, settle each target by cancellation or draining, then close the descriptor before reuse. A shutdown timeout leaves live routes and their backing in place until their terminal completions are consumed.

Runtime behavior requires real Linux 6.18+ for this package.
