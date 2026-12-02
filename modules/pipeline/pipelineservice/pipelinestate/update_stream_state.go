package pipelinestate

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/saturn4er/boilerplate-go/lib/filter"

	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelineconnections"
	"github.com/synclet-io/synclet/pkg/protocol"
)

// UpdateStreamStateParams holds parameters for updating a specific stream's state.
type UpdateStreamStateParams struct {
	ConnectionID    uuid.UUID
	WorkspaceID     uuid.UUID
	StreamName      string
	StreamNamespace string
	StateData       string
}

// UpdateStreamState verifies workspace ownership and updates a stream's state
// while no sync of the connection is active.
type UpdateStreamState struct {
	storage       pipelineservice.Storage
	getConnection *pipelineconnections.GetConnection
	saveSyncState *SaveSyncState
	audit         pipelineservice.AuditRecorder
}

// NewUpdateStreamState creates a new UpdateStreamState use case.
func NewUpdateStreamState(storage pipelineservice.Storage, getConnection *pipelineconnections.GetConnection, saveSyncState *SaveSyncState, audit pipelineservice.AuditRecorder) *UpdateStreamState {
	return &UpdateStreamState{
		storage:       storage,
		getConnection: getConnection,
		saveSyncState: saveSyncState,
		audit:         audit,
	}
}

// Execute verifies the connection, validates the JSON state data, refuses while
// a sync of the connection is scheduled, starting or running, and saves it.
func (uc *UpdateStreamState) Execute(ctx context.Context, params UpdateStreamStateParams) error {
	conn, err := uc.getConnection.Execute(ctx, pipelineconnections.GetConnectionParams{
		ID:          params.ConnectionID,
		WorkspaceID: params.WorkspaceID,
	})
	if err != nil {
		return fmt.Errorf("connection not found in workspace: %w", err)
	}

	if !json.Valid([]byte(params.StateData)) {
		return pipelineservice.ErrStateDataInvalidJSON
	}

	activeJobs, err := uc.storage.Jobs().Find(ctx, &pipelineservice.JobFilter{
		ConnectionID: filter.Equals(params.ConnectionID),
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

	msg := &protocol.AirbyteStateMessage{
		Type: protocol.StateTypeStream,
		Stream: &protocol.AirbyteStreamState{
			StreamDescriptor: protocol.StreamDescriptor{
				Name:      params.StreamName,
				Namespace: params.StreamNamespace,
			},
			StreamState: json.RawMessage(params.StateData),
		},
	}

	if err := uc.saveSyncState.Execute(ctx, SaveSyncStateParams{
		ConnectionID: params.ConnectionID,
		StateMessage: msg,
	}); err != nil {
		return fmt.Errorf("saving stream state: %w", err)
	}

	stream := params.StreamName
	if params.StreamNamespace != "" {
		stream = params.StreamNamespace + "." + params.StreamName
	}

	uc.audit.Record(ctx, pipelineservice.AuditEvent{
		WorkspaceID:   params.WorkspaceID,
		Action:        "update",
		ResourceType:  "connection",
		ResourceID:    conn.ID,
		ResourceLabel: conn.Name,
		After:         map[string]any{"stream_state_set": stream},
	})

	return nil
}
