package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	executorv1 "github.com/synclet-io/synclet/gen/proto/synclet/internalapi/executor/v1"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineexec"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineexec/pipelineexeck8s"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice"
	"github.com/synclet-io/synclet/pkg/mapper"
	"github.com/synclet-io/synclet/pkg/protocol"
)

var heartbeatInterval = 10 * time.Second

// Config holds the configuration for the coordinator process.
// All sensitive config (source/dest configs, catalogs, state) is read from the
// mounted K8s Secret volume at SecretsDir. Non-sensitive metadata is passed via CLI flags.
type Config struct {
	JobID        string
	ConnectionID string
	ServerAddr   string
	DataDir      string
	SecretsDir   string // Path to mounted secrets volume (required)

	SourceID      string // UUID of source entity
	DestinationID string // UUID of destination entity

	SourceImage   string
	SourceCommand []string

	DestImage   string
	DestCommand []string

	// Namespace/prefix rewriting for the message router.
	NamespaceDefinition   string // "source", "destination", "custom"
	CustomNamespaceFormat string
	StreamPrefix          string
}

// Run executes the coordinator lifecycle inside a K8s pod:
// 1. Create FIFOs for inter-container communication
// 2. Write run scripts for source and destination containers
// 3. Signal connectors to start (touch .ready file)
// 4. Create Reporter for gRPC heartbeat/state/log delivery
// 5. Create K8sHandler for side effects
// 6. Run pipelineexec.Run() for message routing
// 7. Report completion via Reporter
//
// Config files (source-config.json, dest-config.json, catalogs, state) are mounted
// directly into connector containers via K8s Secret subPath mounts. The coordinator
// no longer copies files from /secrets to /shared.
//
// Per D-17, all config is received via CLI flags — no job dequeue logic.
func Run(ctx context.Context, cfg Config) error {
	slog.Info("coordinator: starting", "job_id", cfg.JobID, "connection_id", cfg.ConnectionID)

	// 1. Create FIFOs for inter-container communication.
	if err := CreateFIFOs(cfg.DataDir); err != nil {
		return fmt.Errorf("creating FIFOs: %w", err)
	}

	// 2. Write run scripts for source and destination containers.
	if err := WriteRunScript(
		filepath.Join(cfg.DataDir, "source-run.sh"),
		cfg.SourceCommand,
		cfg.DataDir,
		"",               // source reads from its own stdin (no FIFO)
		SourceStdoutFIFO, // source writes to FIFO
		"source.exitcode",
	); err != nil {
		return fmt.Errorf("writing source run script: %w", err)
	}

	if err := WriteRunScript(
		filepath.Join(cfg.DataDir, "dest-run.sh"),
		cfg.DestCommand,
		cfg.DataDir,
		DestStdinFIFO,  // dest reads from FIFO
		DestStdoutFIFO, // dest writes to FIFO
		"dest.exitcode",
	); err != nil {
		return fmt.Errorf("writing dest run script: %w", err)
	}

	// 3. Signal connectors to start.
	if err := WriteReadyFile(cfg.DataDir); err != nil {
		return fmt.Errorf("writing ready file: %w", err)
	}

	slog.Info("coordinator: connectors signaled, starting data pipeline")

	// 4. Create Reporter for gRPC heartbeat/state/log delivery.
	clientOpts, err := clientOptions(cfg.SecretsDir)
	if err != nil {
		return err
	}

	reporter := NewReporter(cfg.ServerAddr, cfg.JobID, cfg.ConnectionID, clientOpts...)

	reporter.Start(ctx)
	defer reporter.Stop()

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var cancelled atomic.Bool

	go heartbeatUntilCancelled(runCtx, reporter, func() {
		cancelled.Store(true)
		cancelRun()
	})

	// 5-6. Run the data pipeline with K8sHandler.
	stats, err := runPipeline(runCtx, cfg, reporter)
	if stats == nil {
		stats = &pipelineexec.Stats{}
	}

	if cancelled.Load() {
		slog.Info("coordinator: job cancelled by server, skipping completion report", "job_id", cfg.JobID, "error", err)

		return nil
	}

	if err != nil && ctx.Err() != nil {
		slog.Warn("coordinator: stopped before the pipeline finished, skipping completion report", "job_id", cfg.JobID, "error", err)

		return nil
	}

	// Read exit codes from connector containers.
	// Connectors write exit code files after the process exits, which may happen
	// slightly after the FIFO streams close. Retry briefly to avoid false -1.
	sourceExit := waitForExitCode(filepath.Join(cfg.DataDir, "source.exitcode"), 10*time.Second)
	destExit := waitForExitCode(filepath.Join(cfg.DataDir, "dest.exitcode"), 10*time.Second)
	slog.Info("coordinator: connector exit codes", "job_id", cfg.JobID, "source_exit", sourceExit, "dest_exit", destExit)

	// 7. Report completion via Reporter.
	completionReq := &executorv1.ReportCompletionRequest{
		Success:         err == nil && sourceExit == 0 && destExit == 0,
		RecordsRead:     stats.RecordsRead,
		RecordsFiltered: stats.RecordsFiltered,
		BytesSynced:     stats.BytesSynced,
		DurationMs:      stats.Duration.Milliseconds(),
		SourceExitCode:  sourceExit,
		DestExitCode:    destExit,
	}

	if err != nil {
		completionReq.ErrorMessage = err.Error()
	} else if sourceExit != 0 {
		completionReq.ErrorMessage = fmt.Sprintf("source connector exited with code %d", sourceExit)
	} else if destExit != 0 {
		completionReq.ErrorMessage = fmt.Sprintf("destination connector exited with code %d", destExit)
	}

	reporter.QueueLog(exitLine(sourceExit, destExit))
	reporter.QueueLog(resultLine(stats, completionReq.GetErrorMessage()))

	reporter.QueueCompletion(completionReq)

	slog.Info("coordinator: completed", "job_id", cfg.JobID, "records_read", stats.RecordsRead)

	return nil
}

func runPipeline(ctx context.Context, cfg Config, reporter *Reporter) (*pipelineexec.Stats, error) {
	// FIFO opens block until both ends connect, so each open also gives up when
	// the context ends or the connector that owns the FIFO has already exited.
	sourceExit := filepath.Join(cfg.DataDir, "source.exitcode")
	destExit := filepath.Join(cfg.DataDir, "dest.exitcode")

	routeCfg := routerConfig(cfg)

	reporter.QueueLog(startLine(cfg, routeCfg.Catalog))

	sourceStdout, err := openFIFO(ctx, filepath.Join(cfg.DataDir, SourceStdoutFIFO), os.O_RDONLY, "source", sourceExit)
	if err != nil {
		return nil, fmt.Errorf("opening source stdout FIFO: %w", err)
	}

	defer func() { _ = sourceStdout.Close() }()

	reporter.QueueLog(jobLogPrefix + "source started")

	destStdin, err := openFIFO(ctx, filepath.Join(cfg.DataDir, DestStdinFIFO), os.O_WRONLY, "destination", destExit)
	if err != nil {
		return nil, fmt.Errorf("opening dest stdin FIFO: %w", err)
	}
	// Note: destStdin is an *os.File which implements io.WriteCloser.
	// pipelineexec.Run will close it when source EOF is reached.

	destStdout, err := openFIFO(ctx, filepath.Join(cfg.DataDir, DestStdoutFIFO), os.O_RDONLY, "destination", destExit)
	if err != nil {
		_ = destStdin.Close()

		return nil, fmt.Errorf("opening dest stdout FIFO: %w", err)
	}

	defer func() { _ = destStdout.Close() }()

	reporter.QueueLog(jobLogPrefix + "destination started")

	transformer, err := loadRecordTransformer(cfg, time.Now().UTC())
	if err != nil {
		_ = destStdin.Close()

		return nil, err
	}

	reporter.ReportRunning(ctx)

	// Create K8s handler for side effects (state, config updates).
	handler := pipelineexeck8s.NewK8sHandler(pipelineexeck8s.K8sHandlerParams{
		Logger:        slog.Default(),
		Reporter:      reporter,
		SourceID:      cfg.SourceID,
		DestinationID: cfg.DestinationID,
	})

	// Route messages using the shared router.
	routeCfg.Transformer = transformer
	routeCfg.Redactor = connectorConfigRedactor(cfg.SecretsDir)

	return pipelineexec.Run(ctx, sourceStdout, destStdin, destStdout, stateLoggingHandler{Handler: handler, log: reporter, redactor: routeCfg.Redactor}, routeCfg, nil)
}

// routerConfig gives the router the source catalog, a namespace rewriter when
// the connection sets a namespace definition, and the source's exit code,
// which its container writes to the data dir after the source FIFO closes.
func routerConfig(cfg Config) pipelineexec.RunConfig {
	routeCfg := pipelineexec.RunConfig{
		SourceSucceeded: func() bool {
			return waitForExitCode(filepath.Join(cfg.DataDir, "source.exitcode"), 10*time.Second) == 0
		},
	}

	sourceCatalogBytes, err := os.ReadFile(filepath.Join(cfg.SecretsDir, "source-catalog"))
	if err != nil {
		slog.Warn("coordinator: could not read source catalog", "error", err)

		return routeCfg
	}

	var catalog protocol.ConfiguredAirbyteCatalog
	if err := json.Unmarshal(sourceCatalogBytes, &catalog); err != nil {
		slog.Error("coordinator: failed to unmarshal source catalog", "error", err)

		return routeCfg
	}

	routeCfg.Catalog = &catalog

	if cfg.NamespaceDefinition != "" {
		var customFmt *string
		if cfg.CustomNamespaceFormat != "" {
			customFmt = &cfg.CustomNamespaceFormat
		}

		var prefix *string
		if cfg.StreamPrefix != "" {
			prefix = &cfg.StreamPrefix
		}

		routeCfg.Rewriter = pipelineexec.NewNamespaceRewriter(&catalog, parseNamespaceDefinition(cfg.NamespaceDefinition), customFmt, prefix)
		slog.Info("coordinator: namespace rewriter created", "namespace_definition", cfg.NamespaceDefinition, "streams", len(catalog.Streams))
	}

	return routeCfg
}

// loadRecordTransformer builds the router's record transformer from the
// configured catalog with mappers and the connection's mapper salt in the
// secrets dir. Without a router catalog records pass unchanged.
func loadRecordTransformer(cfg Config, startedAt time.Time) (*pipelineexec.RecordTransformer, error) {
	catalogBytes, err := os.ReadFile(filepath.Join(cfg.SecretsDir, pipelineexeck8s.RouterCatalogSecretKey))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("reading router catalog: %w", err)
	}

	var catalog protocol.ConfiguredAirbyteCatalog
	if err := json.Unmarshal(catalogBytes, &catalog); err != nil {
		return nil, fmt.Errorf("decoding router catalog: %w", err)
	}

	salt, err := os.ReadFile(filepath.Join(cfg.SecretsDir, pipelineexeck8s.MapperSaltSecretKey))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading mapper salt: %w", err)
	}

	transformer, err := pipelineexec.NewRecordTransformer(&catalog, salt, mapper.SyncInfo{
		StartedAt:  startedAt,
		JobID:      cfg.JobID,
		Connection: cfg.ConnectionID,
	})
	if err != nil {
		return nil, fmt.Errorf("compiling stream mappers: %w", err)
	}

	return transformer, nil
}

// heartbeatUntilCancelled sends heartbeats until ctx is done and calls onCancel
// once the server reports the job as cancelled. Intermediate stats are not
// available during routing (pipelineexec.Stats uses plain int64, not atomic),
// so heartbeats send zeros; final stats go in the completion report.
func heartbeatUntilCancelled(ctx context.Context, reporter *Reporter, onCancel func()) {
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if reporter.SendHeartbeat(ctx, 0, 0) {
				onCancel()

				return
			}
		}
	}
}

// waitForExitCode polls for an exit code file up to the given timeout.
// Connectors write the file after their process exits, which may lag behind
// the FIFO stream closing. Returns -1 if no exit code can be read before the timeout.
func waitForExitCode(path string, timeout time.Duration) int32 {
	deadline := time.Now().Add(timeout)

	for {
		code, err := ReadExitCode(path)
		if err == nil {
			return code
		}

		if time.Now().After(deadline) {
			slog.Warn("coordinator: no exit code after timeout", "path", path, "error", err)

			return -1
		}

		time.Sleep(200 * time.Millisecond)
	}
}

var connectorExitPollInterval = 200 * time.Millisecond

// openFIFO opens a FIFO, giving up when ctx ends. FIFO opens block in the kernel
// until both ends connect, so OpenFile runs in a goroutine. When exitCodePath is
// set and the connector owning the other end writes its exit code before the
// open completes, that connector will never open the FIFO and the open fails.
func openFIFO(ctx context.Context, path string, flag int, connector, exitCodePath string) (*os.File, error) {
	type result struct {
		file *os.File
		err  error
	}
	ch := make(chan result, 1)

	go func() {
		f, err := os.OpenFile(path, flag, 0) //nolint:gosec // path is constructed internally
		ch <- result{f, err}
	}()

	var poll <-chan time.Time

	if exitCodePath != "" {
		ticker := time.NewTicker(connectorExitPollInterval)
		defer ticker.Stop()

		poll = ticker.C
	}

	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), ctx.Err())
		case r := <-ch:
			return r.file, r.err
		case <-poll:
			code, err := ReadExitCode(exitCodePath)
			if err != nil {
				continue
			}

			select {
			case r := <-ch:
				return r.file, r.err
			case <-time.After(connectorExitPollInterval):
			}

			return nil, fmt.Errorf("%s connector exited with code %d before opening %s", connector, code, filepath.Base(path))
		}
	}
}

func parseNamespaceDefinition(s string) pipelineservice.NamespaceDefinition {
	switch s {
	case "Source", "source":
		return pipelineservice.NamespaceDefinitionSource
	case "Destination", "destination":
		return pipelineservice.NamespaceDefinitionDestination
	case "Custom", "custom":
		return pipelineservice.NamespaceDefinitionCustom
	default:
		return pipelineservice.NamespaceDefinitionSource
	}
}

// connectorConfigRedactor masks the source and destination config secrets
// mounted in secretsDir. A config that cannot be read contributes nothing.
func connectorConfigRedactor(secretsDir string) *pipelineexec.Redactor {
	configs := make([]json.RawMessage, 0, 2)

	for _, name := range []string{"source-config", "dest-config"} {
		data, err := os.ReadFile(filepath.Join(secretsDir, name)) //nolint:gosec // fixed file names inside the mounted secrets volume.
		if err != nil {
			slog.Warn("coordinator: could not read connector config for log redaction", "file", name, "error", err)

			continue
		}

		configs = append(configs, data)
	}

	return pipelineexec.NewRedactor(configs...)
}
