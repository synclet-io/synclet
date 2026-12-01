package pipelineservice

import "time"

// Config holds pipeline service configuration injected from the app layer.
type Config struct {
	RuntimeDefaults             RuntimeDefaults
	IdleTimeout                 time.Duration
	MaxConcurrentJobs           int
	ConnectorTaskRetention      time.Duration
	ConnectorTaskPendingTimeout time.Duration
	ConnectorTaskRunningTimeout time.Duration
	DefaultMaxAttempts          int
	ConnectionCheckTimeout      time.Duration
	ConnectorTaskPollInterval   time.Duration
	EventEmitTimeout            time.Duration
	StatsRollupHourlyLookback   time.Duration
	StatsRollupDailyLookback    time.Duration
	RegistryFetchTimeout        time.Duration
	// RegistryAllowPrivateAddresses lets connector registries live on private,
	// loopback or link-local addresses.
	RegistryAllowPrivateAddresses bool
	// JobHeartbeatTimeout is how long a job may go without a heartbeat once its
	// worker has sent one.
	JobHeartbeatTimeout time.Duration
	// JobStartTimeout is how long a claimed job may stay in starting: the time
	// its worker has to come up, pull the connectors and report them started.
	JobStartTimeout time.Duration
	// ExecutorSilenceTimeout is how long an executor stays listed after its
	// last registration heartbeat.
	ExecutorSilenceTimeout time.Duration
	// JobClaimTimeout is how long a scheduled sync job may wait unclaimed
	// before it fails (no live executor in its group) or is marked stalled.
	JobClaimTimeout time.Duration
	// LogArchiveEnabled moves the logs of finished jobs from Postgres to the LogArchive.
	LogArchiveEnabled bool
	// LogArchiveBackend names the configured LogArchive backend.
	LogArchiveBackend string
	// MaxLogLinesPerAttempt caps stored log lines per job attempt; 0 disables the cap.
	MaxLogLinesPerAttempt int
}
