//go:build linux

package main

import (
	"context"
	"slices"
	"testing"

	"code.hybscloud.com/urex"
)

type messageRecorder struct {
	urex.NoopHandler
	messages []string
}

func (r *messageRecorder) HandleData(_ context.Context, _ urex.Conn, data []byte) {
	r.messages = append(r.messages, string(data))
}

func TestFramedStreamExampleEmitsLinesAcrossChunks(t *testing.T) {
	recorder := new(messageRecorder)
	handler := newHandler(recorder)

	handler.HandleData(context.Background(), 1, []byte("alpha\nbe"))
	handler.HandleData(context.Background(), 1, []byte("ta\n"))

	want := []string{"alpha\n", "beta\n"}
	if !slices.Equal(recorder.messages, want) {
		t.Fatalf("messages = %q, want %q", recorder.messages, want)
	}
}
