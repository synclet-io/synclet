package pipelinestate_test

import (
	"context"
	"slices"
	"testing"

	"github.com/go-pnp/go-pnp/pkg/optionutil"
	"github.com/google/uuid"
	"github.com/saturn4er/boilerplate-go/lib/dbutil"
	"github.com/saturn4er/boilerplate-go/lib/filter"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelineconnections"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinestate"
)

type connStateStorage struct {
	*mockStorage
	connections *fakeConnections
	jobs        *fakeStateJobs
}

func (s *connStateStorage) Connections() pipelineservice.ConnectionsStorage { return s.connections }

func (s *connStateStorage) Jobs() pipelineservice.JobsStorage { return s.jobs }

// fakeStateJobs answers Find for a connection and a set of statuses.
type fakeStateJobs struct {
	pipelineservice.JobsStorage
	jobs []*pipelineservice.Job
}

func (s *fakeStateJobs) Find(_ context.Context, f *pipelineservice.JobFilter, _ ...optionutil.Option[dbutil.SelectOptions]) ([]*pipelineservice.Job, error) {
	connID := f.ConnectionID.(*filter.EqualsFilter[uuid.UUID]).Value
	statuses := f.Status.(*filter.InFilter[pipelineservice.JobStatus]).Values

	var found []*pipelineservice.Job

	for _, job := range s.jobs {
		if job.ConnectionID == connID && slices.Contains(statuses, job.Status) {
			found = append(found, job)
		}
	}

	return found, nil
}

type fakeConnections struct {
	pipelineservice.ConnectionsStorage
	conn *pipelineservice.Connection
}

func (s *fakeConnections) First(_ context.Context, f *pipelineservice.ConnectionFilter, _ ...optionutil.Option[dbutil.SelectOptions]) (*pipelineservice.Connection, error) {
	if f.ID.(*filter.EqualsFilter[uuid.UUID]).Value != s.conn.ID ||
		f.WorkspaceID.(*filter.EqualsFilter[uuid.UUID]).Value != s.conn.WorkspaceID {
		return nil, pipelineservice.ErrConnectionNotFound
	}

	cp := *s.conn

	return &cp, nil
}

type recordingAudit struct {
	events []pipelineservice.AuditEvent
}

func (r *recordingAudit) Record(_ context.Context, event pipelineservice.AuditEvent) {
	r.events = append(r.events, event)
}

func newUpdateStreamState(conn *pipelineservice.Connection, audit pipelineservice.AuditRecorder) (*pipelinestate.UpdateStreamState, *connStateStorage) {
	store := &connStateStorage{mockStorage: newMockStorage(), connections: &fakeConnections{conn: conn}, jobs: &fakeStateJobs{}}

	return pipelinestate.NewUpdateStreamState(
		store,
		pipelineconnections.NewGetConnection(store),
		pipelinestate.NewSaveSyncState(store),
		audit,
	), store
}

func TestUpdateStreamState_RecordsAudit(t *testing.T) {
	conn := &pipelineservice.Connection{ID: uuid.New(), WorkspaceID: uuid.New(), Name: "pg -> bq"}

	for _, tc := range []struct {
		name      string
		namespace string
		want      string
	}{
		{name: "with namespace", namespace: "public", want: "public.users"},
		{name: "without namespace", want: "users"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audit := &recordingAudit{}
			uc, store := newUpdateStreamState(conn, audit)

			err := uc.Execute(context.Background(), pipelinestate.UpdateStreamStateParams{
				ConnectionID:    conn.ID,
				WorkspaceID:     conn.WorkspaceID,
				StreamName:      "users",
				StreamNamespace: tc.namespace,
				StateData:       `{"cursor":"42"}`,
			})
			require.NoError(t, err)
			require.Contains(t, store.connStates.states, conn.ID)

			require.Len(t, audit.events, 1)
			event := audit.events[0]
			assert.Equal(t, conn.WorkspaceID, event.WorkspaceID)
			assert.Equal(t, "update", event.Action)
			assert.Equal(t, "connection", event.ResourceType)
			assert.Equal(t, conn.ID, event.ResourceID)
			assert.Equal(t, "pg -> bq", event.ResourceLabel)
			assert.Nil(t, event.Before)
			assert.Equal(t, map[string]any{"stream_state_set": tc.want}, event.After)
		})
	}
}

func TestUpdateStreamState_NoAuditOnFailure(t *testing.T) {
	conn := &pipelineservice.Connection{ID: uuid.New(), WorkspaceID: uuid.New(), Name: "pg -> bq"}

	t.Run("invalid json", func(t *testing.T) {
		audit := &recordingAudit{}
		uc, _ := newUpdateStreamState(conn, audit)

		err := uc.Execute(context.Background(), pipelinestate.UpdateStreamStateParams{
			ConnectionID: conn.ID,
			WorkspaceID:  conn.WorkspaceID,
			StreamName:   "users",
			StateData:    `{not json`,
		})
		require.ErrorIs(t, err, pipelineservice.ErrStateDataInvalidJSON)
		assert.Empty(t, audit.events)
	})

	t.Run("foreign workspace", func(t *testing.T) {
		audit := &recordingAudit{}
		uc, _ := newUpdateStreamState(conn, audit)

		err := uc.Execute(context.Background(), pipelinestate.UpdateStreamStateParams{
			ConnectionID: conn.ID,
			WorkspaceID:  uuid.New(),
			StreamName:   "users",
			StateData:    `{}`,
		})
		require.Error(t, err)
		assert.Empty(t, audit.events)
	})
}

func TestUpdateStreamState_RefusedWhileASyncIsActive(t *testing.T) {
	conn := &pipelineservice.Connection{ID: uuid.New(), WorkspaceID: uuid.New(), Name: "pg -> bq"}

	params := pipelinestate.UpdateStreamStateParams{
		ConnectionID: conn.ID,
		WorkspaceID:  conn.WorkspaceID,
		StreamName:   "users",
		StateData:    `{"cursor":"42"}`,
	}

	for name, status := range map[string]pipelineservice.JobStatus{
		"scheduled": pipelineservice.JobStatusScheduled,
		"starting":  pipelineservice.JobStatusStarting,
		"running":   pipelineservice.JobStatusRunning,
	} {
		t.Run(name, func(t *testing.T) {
			audit := &recordingAudit{}
			uc, store := newUpdateStreamState(conn, audit)
			store.jobs.jobs = []*pipelineservice.Job{{ID: uuid.New(), ConnectionID: conn.ID, Status: status}}

			err := uc.Execute(context.Background(), params)
			require.ErrorIs(t, err, pipelineservice.ErrConnectionSyncActive)
			assert.NotContains(t, store.connStates.states, conn.ID)
			assert.Empty(t, audit.events)
		})
	}

	t.Run("finished jobs and other connections' jobs do not block", func(t *testing.T) {
		uc, store := newUpdateStreamState(conn, &recordingAudit{})
		store.jobs.jobs = []*pipelineservice.Job{
			{ID: uuid.New(), ConnectionID: conn.ID, Status: pipelineservice.JobStatusCompleted},
			{ID: uuid.New(), ConnectionID: conn.ID, Status: pipelineservice.JobStatusFailed},
			{ID: uuid.New(), ConnectionID: uuid.New(), Status: pipelineservice.JobStatusRunning},
		}

		require.NoError(t, uc.Execute(context.Background(), params))
		assert.Contains(t, store.connStates.states, conn.ID)
	})
}
