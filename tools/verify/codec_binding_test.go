// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type codecFixture struct {
	name, root, file, before, after, want string
}

func TestCodecBindingArithmetic(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"signed intermediate", "framer", "decoder.go", "d.read += uint8(n)\n\t\tconsumed += n",
			"d.read += uint8(n)\n\t\tconsumed += n + (0 - 1)", "unsupported decoder arithmetic"},
		{"signed arena", "urex", "native.go", "minimum := o.Messages * spans", "minimum := o.Messages*spans + (0-1)", "unsupported packing arithmetic"},
		{"signed block index", "urex", "native_input.go", "b := &c.inputs[c.active]\n\tstart := b.end",
			"b := &c.inputs[c.active+(0-1)]\n\tstart := b.end", "unsupported receive source"},
	})
}

func TestCodecBindingInput(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"uncompiled receive body", "urex", "native_input.go", "//go:build linux", "//go:build linux && legacyinput", "native_input.go is absent from the compiled urex package"},
		{"shadowed chunk length", "urex", "native.go", "type InputChunk struct {\n\tframer.Chunk", "type InputChunk struct {\n\tframer.Chunk\n\tLength uint64", "InputChunk.Length must select the embedded framer.Chunk field"},
		{"narrow chunk pins", "urex", "native_input.go", "end, loans int", "end int\n\tloans int8", "unsupported owner field inputBlock.loans"},
		{"indirect input backing", "urex", "native_input.go", "data       iobuf.MediumBuffer", "data       *iobuf.MediumBuffer", "input blocks must contain separate 8192-byte arrays"},
	})
}

func TestCodecBindingOutput(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"indirect output blocks", "urex", "native.go", "[]iobuf.MediumBuffer\n", "[]*iobuf.MediumBuffer\n", "output blocks must be separate 8192-byte arrays"},
		{"indirect output header", "urex", "native.go", "[framer.MaxHeaderSize]byte", "[]byte", "header must own its byte array"},
		{"shifted output header", "urex", "native.go", "EncodeHeader(r.header[:]", "EncodeHeader(r.header[1:]", "must encode into the full inline header"},
		{"different compact marker", "framer", "header.go", "dst[0] = 0xfe", "dst[0] = 0xfd", "unrecognized framer.EncodeHeader"},
		{"different default output order", "framer", "header.go", "case nil, binary.BigEndian:\n\t\treturn false, true",
			"case nil, binary.BigEndian:\n\t\treturn true, true", "unrecognized framer.codecByteOrder"},
	})
}

func TestCodecBindingOutputAdmission(t *testing.T) {
	const borrow = "c := f.lookup(e)\n\tif "
	const offer = "c, r := d.lookup(frameSealed)\n\tif "
	const guard = "f.outputClosed(e, c)"
	checkCodecBindings(t, []codecFixture{
		{"borrow bypasses closure", "urex", "native.go", borrow + guard, borrow + "c == nil", "*Framed.Borrow differs"},
		{"offer bypasses closure", "urex", "native.go", offer + guard, offer + "r == nil", "*Framed.TrySend differs"},
	})
}

func TestCodecBindingEndpointLiveness(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"stopped endpoint treated as live", "urex", "policy_state.go", "return s != nil && s.life.Observe().Live", "return s != nil", "*policyState.live differs"},
	})
}

func TestCodecBindingClosedError(t *testing.T) {
	const closed = `ErrClosed = errors.New("urex: closed")`
	checkCodecBindings(t, []codecFixture{
		{"nil refusal", "urex", "errors.go", closed, "ErrClosed error = nil", "unsupported urex.ErrClosed initializer"},
		{"reassigned refusal", "urex", "native.go", "type framedConn struct {", "func init() { ErrClosed = nil }\n\ntype framedConn struct {", "urex.ErrClosed reassigned or addressed"},
		{"writable refusal alias", "urex", "native.go", "type framedConn struct {", "func init() { p := &ErrClosed; *p = nil }\n\ntype framedConn struct {", "urex.ErrClosed reassigned or addressed"},
		{"renamed refusal text", "urex", "errors.go", closed, `ErrClosed = errors.New("output closed")`, ""},
	})
}

func TestCodecBindingSendPublication(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"spend cancellation reserve", "urex", "native_runtime.go", "&f.runtime.writeSQE", "&f.runtime.cancelSQE", "unsupported framed SendOp submission"},
		{"skip first submitted byte", "urex", "operation.go", "ring.SendFD(ctx, iofd.FD(op.FD), op.Buf)", "ring.SendFD(ctx, iofd.FD(op.FD), op.Buf[1:])", "unrecognized SEND source SendOp.submit"},
		{"exchange equal size ABI words", "uring", "entries_unix.go", "off      uint64\n\taddr     uint64", "addr     uint64\n\toff      uint64", "unsupported Linux SQE layout"},
		{"empty retained mirror", "uring", "submit_state.go", "sqeCtx.ExtSQE().SQE = *slot.sqe", "sqeCtx.ExtSQE().SQE = ioUringSqe{}", "unrecognized SEND source *ioUring.publishSubmitSlot"},
	})
}

func TestCodecBindingSocketOptions(t *testing.T) {
	const entry = `func (ur *Uring) socketPayloadOptions(b []byte, opts []OpOptionFunc) (flags uint8, ioprio uint16, offset int64, n int) {
	if len(opts) < 1 {
		return uringOpFlagsNone, uringOpIOPrioNone, 0, len(b)`
	checkCodecBindings(t, []codecFixture{
		{"short default extent", "uring", "interface_internal.go", entry, entry + "-1", "unrecognized SEND source *Uring.socketPayloadOptions"},
		{"equivalent explicit socket option", "uring", "interface_internal.go", "n -= int(opt.Offset)", "n -= int(opt.Offset) + 0", ""},
	})
}

func TestCodecBindingMessages(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"cleared phase taken", "urex", "assembly.go", "\tmessageTaken\n", "\tmessageTaken uint8 = 0\n", "message phases must be distinct"},
		{"queued phase taken", "urex", "assembly.go", "\tmessageTaken\n", "\tmessageTaken = messageQueued\n", "message phases must be distinct"},
		{"distinct alternative phase", "urex", "assembly.go", "\tmessageTaken\n", "\tmessageTaken uint8 = 17\n", ""},
		{"reordered span fields", "urex", "assembly.go", "block, start, end int", "start, block, end int", ""},
	})
}

func TestCodecBindingCompletionCopy(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"repeat first completion", "uring", "cqe_extended_linux.go", "(h + uint32(i)) & mask", "h & mask", "unrecognized SEND source *ioUring.waitBatchExtended"},
		{"read result from flags", "uring", "cqe_extended_unix.go", "Res: e.res, Flags: e.flags", "Res: int32(e.flags), Flags: e.flags", "unrecognized SEND source *ioUringCqe.extendedCQE"},
	})
}

func TestCodecBindingContextReturn(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"clear a preceding slot", "uring", "ctx_pool_unix.go", "/ unsafe.Sizeof(pooledExtSQE{})",
			"/ (2 * unsafe.Sizeof(pooledExtSQE{}))", "unrecognized SEND source *ContextPools.extendedIndex"},
		{"discard returned address", "uring", "interface_linux.go", "ur.ctxPools.PutExtended(sqe)",
			"ur.ctxPools.PutExtended(&ur.ctxPools.extended[0].ext)", "unrecognized SEND source *Uring.PutExtSQE"},
	})
}

func TestCodecBindingCompletionLayout(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"exchange completion fields", "uring", "entries_unix.go", "res      int32\n\tflags    uint32", "flags    uint32\n\tres      int32", "unsupported Linux CQE layout"},
		{"ignore wide completion stride", "uring", "io_uring_linux.go", "return &cq.cqes[int(index)*stride]", "return &cq.cqes[int(index)]", "unrecognized SEND source *ioUringCq.cqeAt"},
	})
}

func TestCodecBindingCompletionDispatch(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"repeat first polled reply", "urex", "runtime.go",
			"\n\tfor i := range n {\n\t\tr.handleExtCQE(ctx, &r.backend.cqes[i])",
			"\n\tfor range n {\n\t\tr.handleExtCQE(ctx, &r.backend.cqes[0])", "unrecognized SEND source *Runtime.poll"},
		{"repeat first drained reply", "urex", "runtime.go",
			"\n\t\tfor i := range n {\n\t\t\tr.handleExtCQE(ctx, &r.backend.cqes[i])",
			"\n\t\tfor range n {\n\t\t\tr.handleExtCQE(ctx, &r.backend.cqes[0])", "unrecognized SEND source *Runtime.drainStep"},
	})
}

func TestCodecBindingOutcomes(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"live equals ended", "framer", "decoder.go", "decoderEnded = iota + 1", "decoderEnded = iota", "decoder terminal states must be distinct"},
		{"same error", "framer", "errors.go", `errors.New("framer: message too long")`, "ErrMore", "unsupported decoder error identities"},
		{"same text fresh error", "framer", "errors.go", "framer: message too long", "io: expect more", ""},
		{"rebound sentinel", "urex", "native.go", "type framedConn struct {", "func init() { framer.ErrTooLong = framer.ErrMore }\n\ntype framedConn struct {", "framer.ErrTooLong reassigned or addressed"},
	})
}

func TestCodecBindingMethods(t *testing.T) {
	checkCodecBindings(t, []codecFixture{
		{"finish on fresh decoder", "urex", "native_runtime.go", "if err := c.decoder.Finish();", "var fresh framer.Decoder\n\tif err := fresh.Finish();", "must select framer.Decoder.Finish on the decoded resident field"},
		{"shadowed primitive", "framer", "decoder.go", "type Decoder struct {", "func min(x,y uint64) uint64 { return x }\n\ntype Decoder struct {", "shadowed decoder primitive min"},
		{"aliased receiver", "urex", "native.go", "type framedConn struct {", "type selectedDecoder = framer.Decoder\n\ntype framedConn struct {", ""},
		{"substituted method", "urex", "native.go", "type framedConn struct {", `type selectedDecoder struct { framer.Decoder }

func (d *selectedDecoder) Decode(b []byte) (int,framer.Chunk,error) {
	n,c,err := d.Decoder.Decode(b)
	if !c.End && len(c.Data)==0 { c.Begin=false }
	return n,c,err
}

type framedConn struct {`, "must select the direct framer.Decoder.Decode"},
	})
}

// Each fixture builds a real urex package against its isolated dependency.
// Unchanged files are read through symlinks; changes only replace local copies.
func checkCodecBindings(t *testing.T, fixtures []codecFixture) {
	t.Helper()
	source, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	baseline := map[string]string{}
	original, err := selectedCodec(source, map[string]string{}, baseline)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := framedSource(source, baseline); err != nil {
		t.Fatalf("unmodified urex source: %v", err)
	}
	for _, test := range fixtures {
		t.Run(test.name, func(t *testing.T) {
			tmp := t.TempDir()
			product := filepath.Join(tmp, "urex")
			module, version, dep, origin := framerPath, original.version, "framer", filepath.Dir(original.path)
			if test.root == "uring" {
				dep, module, version, origin = "uring", uringPath, original.ringVersion, original.ringDir
			}
			copyCodecFixture(t, product, source, true, test.root == "urex", test.file)
			copyCodecFixture(t, filepath.Join(tmp, dep), origin, false, test.root == dep, test.file)
			if version != "" {
				module += "@" + version
			}
			if _, diag, code := run(product, "go", "mod", "edit", "-replace", module+"="+filepath.Join(tmp, dep)); code != 0 {
				t.Fatalf("select test dependency: %s", diag)
			}
			path := filepath.Join(tmp, test.root, test.file)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			s := string(b)
			if test.name == "uncompiled receive body" {
				active := strings.Replace(s, "//go:build linux", "//go:build linux && !legacyinput", 1)
				active = strings.Replace(active, "b.end = start + count", "b.end = count", 1)
				if err := os.WriteFile(filepath.Join(product, "native_input_selected.go"), []byte(active), 0600); err != nil {
					t.Fatal(err)
				}
			}
			change := func(old, new string) {
				t.Helper()
				if strings.Count(s, old) != 1 {
					t.Fatalf("expected one site for %q", old)
				}
				s = strings.Replace(s, old, new, 1)
			}
			if test.name == "indirect output blocks" {
				change("make([]iobuf.MediumBuffer, o.Blocks)", "make([]*iobuf.MediumBuffer, o.Blocks)")
			}
			if strings.Contains(test.after, "type selectedDecoder") {
				change(" framer.Decoder\n", " selectedDecoder\n")
				if test.want != "" {
					change("c.decoder, _ =", "c.decoder.Decoder, _ =")
				}
			}
			change(test.before, test.after)
			if err := os.WriteFile(path, []byte(s), 0600); err != nil {
				t.Fatal(err)
			}
			hashes := map[string]string{}
			input, err := selectedCodec(product, map[string]string{}, hashes)
			if err == nil {
				_, err = codecSource(input.data)
			}
			if err == nil {
				_, err = framedSource(product, hashes)
			}
			if test.want != "" {
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("expected %q, got %v", test.want, err)
				}
			} else if err != nil {
				t.Fatal(err)
			} else {
				key := test.root + "/" + test.file
				if test.root == "uring" {
					key = "imports/" + uringPath + "/" + test.file
				}
				if hashes[key] == baseline[key] {
					t.Fatalf("changed compiled source missing from manifest: %s", key)
				}
			}
		})
	}
}

// A two-byte array compiles but cannot hold the header for length 254.
// A three-byte array suffices for every length the owner can commit. The
// generated storage theorem makes this distinction from the compiled type.
func TestCompiledOutputHeaderCapacity(t *testing.T) {
	for _, fixture := range []struct{ array, capacity string }{{"[2]byte", "2"}, {"[1 + 2]byte", "3"}, {"[9]byte", "9"}} {
		t.Run(fixture.capacity, func(t *testing.T) {
			output := compiledOutputFixture(t, "[framer.MaxHeaderSize]byte", fixture.array)
			if !strings.Contains(output, "def headerCapacity : Nat := "+fixture.capacity+"\n") {
				t.Fatalf("missing compiled header capacity %s", fixture.capacity)
			}
		})
	}
}

func TestCompiledOutputRecordLayout(t *testing.T) {
	const record = "type frameRecord struct {"
	layout := func(decl string) (stride, header int) {
		t.Helper()
		output := compiledOutputFixture(t, record, decl)
		_, fields, ok := strings.Cut(output, "def recordShape : OutputMemory.RecordShape := ⟨")
		if !ok {
			t.Fatal("missing compiled frameRecord layout")
		}
		if _, err := fmt.Sscanf(fields, "%d,%d,", &stride, &header); err != nil {
			t.Fatal(err)
		}
		return stride, header
	}
	stride, header := layout(record)
	paddedStride, paddedHeader := layout(record + "\n\t_ [16]byte")
	if paddedStride != stride+16 || paddedHeader != header+16 {
		t.Fatalf("16 bytes of leading padding moved the stride by %d and the header by %d", paddedStride-stride, paddedHeader-header)
	}
}

func compiledOutputFixture(t *testing.T, before, after string) string {
	t.Helper()
	source, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	product := filepath.Join(t.TempDir(), "urex")
	copyCodecFixture(t, product, source, true, true, "native.go")
	path := filepath.Join(product, "native.go")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), before) != 1 {
		t.Fatalf("expected one occurrence of %q", before)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), before, after, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	input, err := selectedCodec(product, map[string]string{}, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	return input.output
}

// Only regular files that the fixture edits need private copies.
func copyCodecFixture(t *testing.T, dest, source string, product, alters bool, alteredFile string) {
	t.Helper()
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "_test.go") || product && entry.IsDir() {
			continue
		}
		from, to := filepath.Join(source, name), filepath.Join(dest, name)
		if product && (name == "go.mod" || name == "go.sum") || alters && name == alteredFile {
			b, err := os.ReadFile(from)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(to, b, 0600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Symlink(from, to); err != nil {
			t.Fatal(err)
		}
	}
}
