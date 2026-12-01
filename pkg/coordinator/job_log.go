package coordinator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/synclet-io/synclet/modules/pipeline/pipelineexec"
	"github.com/synclet-io/synclet/pkg/protocol"
)

// jobLogPrefix marks the lines the coordinator writes to the job log itself.
const jobLogPrefix = "[synclet] "

// maxLoggedStreams bounds the stream names listed in the start line.
const maxLoggedStreams = 50

// maxLoggedStateSize bounds the stream state shown in a state line.
const maxLoggedStateSize = 512

// lineQueue receives lines of the job log.
type lineQueue interface {
	QueueLog(line string)
}

func startLine(cfg Config, catalog *protocol.ConfiguredAirbyteCatalog) string {
	line := fmt.Sprintf("%sstarting sync: source %s, destination %s", jobLogPrefix, cfg.SourceImage, cfg.DestImage)
	if catalog == nil {
		return line
	}

	names := make([]string, 0, len(catalog.Streams))
	for _, configured := range catalog.Streams {
		names = append(names, streamName(configured.Stream.Namespace, configured.Stream.Name))
	}

	listed := names
	if len(listed) > maxLoggedStreams {
		listed = listed[:maxLoggedStreams]
	}

	line += fmt.Sprintf(", %d streams: %s", len(names), strings.Join(listed, ", "))
	if hidden := len(names) - len(listed); hidden > 0 {
		line += fmt.Sprintf(" and %d more", hidden)
	}

	return line
}

func stateLine(msg *protocol.AirbyteStateMessage) string {
	scope := "connection"
	if msg.Stream != nil {
		scope = "stream " + streamName(msg.Stream.StreamDescriptor.Namespace, msg.Stream.StreamDescriptor.Name)
	}

	line := fmt.Sprintf("%sstate of %s confirmed by the destination", jobLogPrefix, scope)
	if msg.SourceStats != nil {
		line += fmt.Sprintf(" after %d records", int64(msg.SourceStats.RecordCount))
	}

	if msg.Stream != nil && len(msg.Stream.StreamState) > 0 {
		line += ": " + cutState(string(msg.Stream.StreamState))
	}

	return line
}

func cutState(state string) string {
	if len(state) <= maxLoggedStateSize {
		return state
	}

	return strings.ToValidUTF8(state[:maxLoggedStateSize], "") + "..."
}

func exitLine(sourceExit, destExit int32) string {
	return fmt.Sprintf("%ssource exited with code %d, destination exited with code %d", jobLogPrefix, sourceExit, destExit)
}

func resultLine(stats *pipelineexec.Stats, errorMessage string) string {
	summary := fmt.Sprintf("%d records read, %d filtered, %d bytes synced in %s",
		stats.RecordsRead, stats.RecordsFiltered, stats.BytesSynced, stats.Duration.Round(time.Second))

	if errorMessage != "" {
		return fmt.Sprintf("%ssync failed: %s (%s)", jobLogPrefix, errorMessage, summary)
	}

	return fmt.Sprintf("%ssync finished: %s", jobLogPrefix, summary)
}

func streamName(namespace, name string) string {
	if namespace == "" {
		return name
	}

	return namespace + "." + name
}

// stateLoggingHandler writes a job log line for every state the destination
// confirms, with connector config secrets masked.
type stateLoggingHandler struct {
	pipelineexec.Handler

	log      lineQueue
	redactor *pipelineexec.Redactor
}

func (h stateLoggingHandler) OnStateConfirmed(ctx context.Context, msg *protocol.AirbyteStateMessage) error {
	h.log.QueueLog(h.redactor.Redact(stateLine(msg)))

	return h.Handler.OnStateConfirmed(ctx, msg)
}
