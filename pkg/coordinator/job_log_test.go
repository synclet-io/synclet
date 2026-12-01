package coordinator

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/synclet-io/synclet/modules/pipeline/pipelineexec"
	"github.com/synclet-io/synclet/pkg/protocol"
)

type recordedLines []string

func (l *recordedLines) QueueLog(line string) { *l = append(*l, line) }

func catalogOf(streams ...protocol.AirbyteStream) *protocol.ConfiguredAirbyteCatalog {
	catalog := &protocol.ConfiguredAirbyteCatalog{}
	for _, stream := range streams {
		catalog.Streams = append(catalog.Streams, protocol.ConfiguredAirbyteStream{Stream: stream})
	}

	return catalog
}

func TestStartLine(t *testing.T) {
	cfg := Config{SourceImage: "source:1", DestImage: "dest:2"}

	assert.Equal(t, "[synclet] starting sync: source source:1, destination dest:2", startLine(cfg, nil))
	assert.Equal(t,
		"[synclet] starting sync: source source:1, destination dest:2, 2 streams: orders, public.users",
		startLine(cfg, catalogOf(protocol.AirbyteStream{Name: "orders"}, protocol.AirbyteStream{Name: "users", Namespace: "public"})))

	streams := make([]protocol.AirbyteStream, 0, maxLoggedStreams+3)
	for i := range maxLoggedStreams + 3 {
		streams = append(streams, protocol.AirbyteStream{Name: fmt.Sprintf("s%d", i)})
	}

	line := startLine(cfg, catalogOf(streams...))
	assert.Contains(t, line, fmt.Sprintf("%d streams: s0, ", maxLoggedStreams+3))
	assert.NotContains(t, line, fmt.Sprintf("s%d", maxLoggedStreams))
	assert.Contains(t, line, " and 3 more")
}

func TestResultLine(t *testing.T) {
	stats := &pipelineexec.Stats{RecordsRead: 792, RecordsFiltered: 2, BytesSynced: 1024, Duration: 26400 * time.Millisecond}

	assert.Equal(t, "[synclet] sync finished: 792 records read, 2 filtered, 1024 bytes synced in 26s", resultLine(stats, ""))
	assert.Equal(t,
		"[synclet] sync failed: source connector exited with code 1 (792 records read, 2 filtered, 1024 bytes synced in 26s)",
		resultLine(stats, "source connector exited with code 1"))
	assert.Equal(t, "[synclet] source exited with code 1, destination exited with code 0", exitLine(1, 0))
}

type confirmedStates struct {
	pipelineexec.DefaultHandler

	states []*protocol.AirbyteStateMessage
}

func (h *confirmedStates) OnStateConfirmed(_ context.Context, msg *protocol.AirbyteStateMessage) error {
	h.states = append(h.states, msg)

	return nil
}

func TestStateLoggingHandler(t *testing.T) {
	var lines recordedLines

	inner := &confirmedStates{}
	handler := stateLoggingHandler{
		Handler:  inner,
		log:      &lines,
		redactor: pipelineexec.NewRedactor(json.RawMessage(`{"password":"2026-12-01"}`)),
	}

	streamState := &protocol.AirbyteStateMessage{
		Stream: &protocol.AirbyteStreamState{
			StreamDescriptor: protocol.StreamDescriptor{Name: "orders", Namespace: "shop"},
			StreamState:      json.RawMessage(`{"updated_at":"2026-12-01"}`),
		},
		SourceStats: &protocol.StateStats{RecordCount: 500},
	}
	globalState := &protocol.AirbyteStateMessage{}

	require.NoError(t, handler.OnStateConfirmed(t.Context(), streamState))
	require.NoError(t, handler.OnStateConfirmed(t.Context(), globalState))

	assert.Equal(t, recordedLines{
		"[synclet] state of stream shop.orders confirmed by the destination after 500 records: {\"updated_at\":\"***\"}",
		"[synclet] state of connection confirmed by the destination",
	}, lines)
	assert.Equal(t, []*protocol.AirbyteStateMessage{streamState, globalState}, inner.states)
}

func TestStateLineCutsLongState(t *testing.T) {
	msg := &protocol.AirbyteStateMessage{Stream: &protocol.AirbyteStreamState{
		StreamDescriptor: protocol.StreamDescriptor{Name: "orders"},
		StreamState:      json.RawMessage(`"` + strings.Repeat("a", maxLoggedStateSize) + `"`),
	}}

	assert.Equal(t,
		`[synclet] state of stream orders confirmed by the destination: "`+strings.Repeat("a", maxLoggedStateSize-1)+"...",
		stateLine(msg))
}
