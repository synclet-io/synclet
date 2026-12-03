package pipelinestate

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/saturn4er/boilerplate-go/lib/filter"

	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice"
)

// ensureNoActiveSync returns ErrConnectionSyncActive while a job of the
// connection is scheduled, starting or running: such a sync writes its own
// checkpoints over the connection's state.
func ensureNoActiveSync(ctx context.Context, storage pipelineservice.Storage, connectionID uuid.UUID) error {
	activeJobs, err := storage.Jobs().Find(ctx, &pipelineservice.JobFilter{
		ConnectionID: filter.Equals(connectionID),
		Status: filter.In(
			pipelineservice.JobStatusScheduled, pipelineservice.JobStatusStarting, pipelineservice.JobStatusRunning,
		),
	})
	if err != nil {
		return fmt.Errorf("finding active jobs of the connection: %w", err)
	}

	if len(activeJobs) > 0 {
		return pipelineservice.ErrConnectionSyncActive
	}

	return nil
}
