package pipelinestate_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelineconnections"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinestate"
)

const usersStateBlob = `[{"type":"STREAM","stream":{"stream_descriptor":{"name":"users"},"stream_state":{"cursor":"100"}}}]`

func newStateStore(conn *pipelineservice.Connection) *connStateStorage {
	store := &connStateStorage{mockStorage: newMockStorage(), connections: &fakeConnections{conn: conn}, jobs: &fakeStateJobs{}}
	store.connStates.states[conn.ID] = &pipelineservice.ConnectionState{
		ConnectionID: conn.ID,
		StateType:    "stream",
		StateBlob:    usersStateBlob,
	}

	return store
}

func TestResetState_RefusedWhileASyncIsActive(t *testing.T) {
	conn := &pipelineservice.Connection{ID: uuid.New(), WorkspaceID: uuid.New(), Name: "pg -> bq"}

	resets := map[string]func(store *connStateStorage, audit pipelineservice.AuditRecorder) error{
		"stream": func(store *connStateStorage, audit pipelineservice.AuditRecorder) error {
			uc := pipelinestate.NewResetStreamState(store, pipelineconnections.NewGetConnection(store), pipelinestate.NewClearSyncState(store), audit)

			return uc.Execute(context.Background(), pipelinestate.ResetStreamStateParams{
				ConnectionID: conn.ID,
				WorkspaceID:  conn.WorkspaceID,
				StreamName:   "users",
			})
		},
		"connection": func(store *connStateStorage, audit pipelineservice.AuditRecorder) error {
			uc := pipelinestate.NewResetConnectionState(store, pipelineconnections.NewGetConnection(store), pipelinestate.NewClearSyncState(store), audit)

			return uc.Execute(context.Background(), pipelinestate.ResetConnectionStateParams{
				ConnectionID: conn.ID,
				WorkspaceID:  conn.WorkspaceID,
			})
		},
	}

	statuses := map[string]pipelineservice.JobStatus{
		"scheduled": pipelineservice.JobStatusScheduled,
		"starting":  pipelineservice.JobStatusStarting,
		"running":   pipelineservice.JobStatusRunning,
	}

	for resetName, reset := range resets {
		for statusName, status := range statuses {
			t.Run(resetName+" reset with a "+statusName+" job", func(t *testing.T) {
				store := newStateStore(conn)
				store.jobs.jobs = []*pipelineservice.Job{{ID: uuid.New(), ConnectionID: conn.ID, Status: status}}
				audit := &recordingAudit{}

				err := reset(store, audit)
				require.ErrorIs(t, err, pipelineservice.ErrConnectionSyncActive)
				require.Contains(t, store.connStates.states, conn.ID)
				assert.JSONEq(t, usersStateBlob, store.connStates.states[conn.ID].StateBlob)
				assert.Empty(t, audit.events)
			})
		}

		t.Run(resetName+" reset with finished jobs and other connections' jobs", func(t *testing.T) {
			store := newStateStore(conn)
			store.jobs.jobs = []*pipelineservice.Job{
				{ID: uuid.New(), ConnectionID: conn.ID, Status: pipelineservice.JobStatusCompleted},
				{ID: uuid.New(), ConnectionID: conn.ID, Status: pipelineservice.JobStatusFailed},
				{ID: uuid.New(), ConnectionID: uuid.New(), Status: pipelineservice.JobStatusRunning},
			}
			audit := &recordingAudit{}

			require.NoError(t, reset(store, audit))
			assert.Len(t, audit.events, 1)
		})
	}
}
