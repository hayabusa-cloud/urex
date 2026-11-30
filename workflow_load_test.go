// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux && (amd64 || arm64 || riscv64 || loong64)

package urex_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/zcall"
)

const loadChild = "UREX_WORKFLOW_BENCH_CHILD"
const loadCPUClock = 2 // Linux CLOCK_PROCESS_CPUTIME_ID

type loadSample struct {
	ID                 int
	Sent, Issued, Seen int64
}
type loadReport struct {
	Offered, Rejected, RejectedAtCutoff int
	Samples                             []loadSample
}

func loadNow() int64 { return urex.WorkflowClockForTest(zcall.CLOCK_MONOTONIC) }

func runLoadClient(rate, count int, start int64) error {
	f := os.NewFile(3, "workflow peer")
	conn, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	due := func(id int) int64 { return start + int64(id)*int64(time.Second)/int64(rate) }
	pending := make(chan int, 64)
	written := make(chan loadSample, count)
	sender := make(chan error, 1)
	go func() {
		defer close(written)
		for id := range pending {
			var frame [33]byte
			frame[0] = 32
			binary.BigEndian.PutUint64(frame[1:], uint64(id))
			sample := loadSample{ID: id, Sent: loadNow()}
			if n, err := conn.Write(frame[:]); err != nil || n != len(frame) {
				sender <- fmt.Errorf("write %d: %d, %v", id, n, err)
				return
			}
			sample.Issued = loadNow()
			written <- sample
		}
		sender <- nil
	}()
	var report loadReport
	report.Samples = make([]loadSample, 0, count)
	reader := make(chan error, 1)
	go func() {
		for sample := range written {
			var got, want [33]byte
			want[0] = 32
			binary.BigEndian.PutUint64(want[1:], uint64(sample.ID))
			if _, err := io.ReadFull(conn, got[:]); err != nil {
				reader <- err
				return
			}
			sample.Seen = loadNow()
			if got != want {
				reader <- fmt.Errorf("unexpected echo for %d", sample.ID)
				return
			}
			report.Samples = append(report.Samples, sample)
		}
		reader <- nil
	}()
	rejected, rejectedAtCutoff := 0, 0
	cutoff := due(count)
	for id := range count {
		time.Sleep(time.Duration(due(id) - loadNow()))
		select {
		case pending <- id:
		default:
			rejected++
			if loadNow() <= cutoff {
				rejectedAtCutoff++
			}
		}
	}
	close(pending)
	if err := <-sender; err != nil {
		return err
	}
	if err := <-reader; err != nil {
		return err
	}
	report.Offered, report.Rejected, report.RejectedAtCutoff = count, rejected, rejectedAtCutoff
	return json.NewEncoder(os.Stdout).Encode(report)
}

func init() {
	request := os.Getenv(loadChild)
	if request == "" {
		return
	}
	var rate, count int
	var start int64
	if n, err := fmt.Sscanf(request, "%d/%d/%d", &rate, &count, &start); err != nil || n != 3 || rate <= 0 || count <= 0 {
		fmt.Fprintln(os.Stderr, "invalid workflow client schedule")
		os.Exit(2)
	}
	if err := runLoadClient(rate, count, start); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type workflowLoad struct {
	report                                                      loadReport
	atCutoff, issuedAtCutoff, admittedAtCutoff, retiredAtCutoff int
	quarters                                                    [4]int
	cpu, drain, maxLate, peakBytes, idleCPU                     int64
	tails                                                       []int64
}

func measureWorkflowLoad(b *testing.B, mode string, rate int, window time.Duration) workflowLoad {
	b.Helper()
	h := newWorkflowHarness(b, mode)
	h.cycle()
	dup, err := h.peer.FD().Dup()
	if err != nil {
		b.Fatal(err)
	}
	file := os.NewFile(uintptr(dup), "workflow peer")
	defer file.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	count := int(int64(rate) * int64(window) / int64(time.Second))
	start := loadNow() + int64(100*time.Millisecond)
	cmd.Env = append(os.Environ(), loadChild+"="+fmt.Sprintf("%d/%d/%d", rate, count, start))
	cmd.ExtraFiles = []*os.File{file}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		b.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	defer func() {
		if finished != nil {
			_ = cmd.Process.Kill()
			<-finished
		}
	}()
	cutoff := start + int64(window)
	limit := cutoff + int64(18*time.Second)
	var data workflowLoad
	var ioxWait iox.Backoff
	var advances, retired, admitted int
	nextSample := start
	idleStart := urex.WorkflowClockForTest(loadCPUClock)
	cpuStart := idleStart
	measuring := false
	var retirementTime, retirementCPU int64
	for loadNow() < limit {
		now := loadNow()
		if !measuring && now >= start {
			cpuStart = urex.WorkflowClockForTest(loadCPUClock)
			data.idleCPU = cpuStart - idleStart
			measuring = true
		}
		err := h.rt.Poll()
		if err != nil && !iox.IsWouldBlock(err) {
			b.Fatal(err)
		}
		step := h.step()
		if step == urex.ErrMore {
			advances++
			if advances%5 == 4 {
				admitted++
				if loadNow() <= cutoff {
					data.admittedAtCutoff++
				}
			}
			if advances%5 == 0 {
				retired++
				retirementTime = loadNow()
				if retirementTime <= cutoff {
					data.retiredAtCutoff++
				}
				retirementCPU = urex.WorkflowClockForTest(loadCPUClock)
			}
		} else if step != urex.ErrWouldBlock {
			b.Fatal(step)
		}
		if now >= nextSample && now <= cutoff {
			data.peakBytes = max(data.peakBytes, int64(h.p.Stats().Used.Bytes))
			nextSample = now + int64(time.Millisecond)
		}
		if finished != nil {
			select {
			case err := <-finished:
				finished = nil
				if err != nil {
					b.Fatalf("client: %v, %s", err, stderr.String())
				}
				if err = json.Unmarshal(stdout.Bytes(), &data.report); err != nil {
					b.Fatal(err)
				}
			default:
			}
		}
		if finished == nil && retired == len(data.report.Samples) {
			break
		}
		if iox.IsWouldBlock(err) && step == urex.ErrWouldBlock {
			ioxWait.Wait()
		} else {
			ioxWait.Reset()
		}
	}
	data.cpu = max(0, retirementCPU-cpuStart)
	if finished != nil || data.report.Offered != count || admitted != retired || retired != len(data.report.Samples) || count != retired+data.report.Rejected {
		b.Fatalf("unreconciled offered=%d admitted=%d retired=%d rejected=%d", count, admitted, retired, data.report.Rejected)
	}
	for _, v := range data.report.Samples {
		if v.Issued <= cutoff {
			data.issuedAtCutoff++
		}
		due := start + int64(v.ID)*int64(time.Second)/int64(rate)
		data.maxLate = max(data.maxLate, v.Sent-due)
		data.drain = max(data.drain, v.Seen-cutoff)
		data.tails = append(data.tails, v.Seen-due)
		for j := range data.quarters {
			if v.Seen <= start+int64(window)*int64(j+1)/4 {
				data.quarters[j]++
			}
		}
	}
	data.drain = max(data.drain, retirementTime-cutoff)
	data.atCutoff = data.quarters[3]
	slices.Sort(data.tails)
	if os.Getenv("UREX_WORKFLOW_TRACE") == "1" {
		b.Logf("samples rate=%d start=%d %s", rate, start, stdout.Bytes())
	}
	return data
}

func BenchmarkWorkflowOffered32(b *testing.B) {
	// Each sub-benchmark measures one fixed arrival window per iteration.
	best := 0
	for rate := 1000; rate <= 64000; rate *= 2 {
		var stable bool
		b.Run("calibrate/"+strconv.Itoa(rate), func(b *testing.B) {
			for range b.N {
				s := measureWorkflowLoad(b, "Direct", rate, 500*time.Millisecond)
				stable = s.report.Rejected == 0
				for j, n := range s.quarters {
					stable = stable && n*400 >= 95*(j+1)*s.report.Offered
				}
				b.Logf("offered=%d rejected=%d completed at each quarter=%v", s.report.Offered, s.report.Rejected, s.quarters)
			}
		})
		if stable {
			best = rate
		}
	}
	if best == 0 {
		b.Fatal("no sustainable direct calibration rate")
	}
	// The 110% schedule can still be sustainable after the short calibration.
	// Exercise both modes at the calibration ceiling or twice the reference.
	for _, rate := range []int{best / 2, best * 90 / 100, best * 110 / 100, max(64000, 2*best)} {
		for _, mode := range []string{"Direct", "Lowered"} {
			b.Run(mode+"/"+strconv.Itoa(rate), func(b *testing.B) {
				for range b.N {
					s := measureWorkflowLoad(b, mode, rate, 2*time.Second)
					n := len(s.tails)
					b.Logf("reference=%d offered=%d rejected=%d completed=%d cutoff=%d quarters=%v drain=%s peak_charge=%d maximum_send_lateness=%s idle_process_CPU=%s", best, s.report.Offered, s.report.Rejected, n, s.atCutoff, s.quarters, time.Duration(s.drain), s.peakBytes, time.Duration(s.maxLate), time.Duration(s.idleCPU))
					b.Logf("cutoff issued=%d admitted=%d retired=%d observed=%d rejected=%d", s.issuedAtCutoff, s.admittedAtCutoff, s.retiredAtCutoff, s.atCutoff, s.report.RejectedAtCutoff)
					if n > 0 {
						b.ReportMetric(float64(s.cpu)/float64(n), "server-nsCPU/completion")
					}
					if n >= 100 {
						b.ReportMetric(float64(s.tails[(99*n+99)/100-1]), "p99-ns")
					}
					if n >= 10000 {
						b.ReportMetric(float64(s.tails[(999*n+999)/1000-1]), "p99.9-ns")
					}
				}
			})
		}
	}
}
