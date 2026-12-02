package pipelineconnect

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-pnp/go-pnp/pkg/optionutil"
	"github.com/google/uuid"
	"github.com/saturn4er/boilerplate-go/lib/dbutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	pipelinev1 "github.com/synclet-io/synclet/gen/proto/synclet/publicapi/pipeline/v1"
	"github.com/synclet-io/synclet/modules/pipeline/internal/pipelinefake"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinedestinations"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinesources"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinetasks"
	"github.com/synclet-io/synclet/pkg/connectutil"
)

// checkGroupStorage has no live executor, so a connection check fails naming
// the group it was created for.
type checkGroupStorage struct {
	*pipelinefake.Storage
	connector *pipelineservice.ManagedConnector
}

func (s *checkGroupStorage) ManagedConnectors() pipelineservice.ManagedConnectorsStorage {
	return checkGroupConnectors{connector: s.connector}
}

type checkGroupConnectors struct {
	pipelineservice.ManagedConnectorsStorage
	connector *pipelineservice.ManagedConnector
}

func (c checkGroupConnectors) First(context.Context, *pipelineservice.ManagedConnectorFilter, ...optionutil.Option[dbutil.SelectOptions]) (*pipelineservice.ManagedConnector, error) {
	return c.connector, nil
}

type noAudit struct{}

func (noAudit) Record(context.Context, pipelineservice.AuditEvent) {}

func TestConnectionCheckRunsInExecutorGroup(t *testing.T) {
	workspaceID := uuid.New()
	ctx := connectutil.ContextWithWorkspaceID(t.Context(), workspaceID)
	connector := &pipelineservice.ManagedConnector{ID: uuid.New(), WorkspaceID: workspaceID, Spec: "{}"}
	config, err := structpb.NewStruct(map[string]any{"host": "db"})
	require.NoError(t, err)

	storage := &checkGroupStorage{Storage: pipelinefake.New(), connector: connector}
	source := &pipelineservice.Source{ID: uuid.New(), WorkspaceID: workspaceID, ManagedConnectorID: connector.ID, Config: "{}", ExecutorGroup: "us"}
	destination := &pipelineservice.Destination{ID: uuid.New(), WorkspaceID: workspaceID, ManagedConnectorID: connector.ID, Config: "{}", ExecutorGroup: "us"}

	storage.SourcesTable.Insert(source)
	storage.DestinationsTable.Insert(destination)

	createCheckTask := pipelinetasks.NewCreateCheckTask(storage, nil, noAudit{}, pipelineservice.Config{ExecutorSilenceTimeout: time.Minute})
	sources := &SourceHandler{
		createCheckTask:        createCheckTask,
		getSource:              pipelinesources.NewGetSource(storage),
		connectionCheckTimeout: time.Second,
	}
	destinations := &DestinationHandler{
		createCheckTask:        createCheckTask,
		getDestination:         pipelinedestinations.NewGetDestination(storage),
		connectionCheckTimeout: time.Second,
	}

	tests := []struct {
		name  string
		group string
		call  func() error
	}{
		{
			name:  "created source is checked in the requested group",
			group: "eu",
			call: func() error {
				_, err := sources.CreateSource(ctx, connect.NewRequest(&pipelinev1.CreateSourceRequest{
					Name: "s", ManagedConnectorId: connector.ID.String(), Config: config, ExecutorGroup: "eu",
				}))

				return err
			},
		},
		{
			name:  "updated source is checked in its own group",
			group: "us",
			call: func() error {
				_, err := sources.UpdateSource(ctx, connect.NewRequest(&pipelinev1.UpdateSourceRequest{
					Id: source.ID.String(), Config: config,
				}))

				return err
			},
		},
		{
			name:  "source moved with a new config is checked in the target group",
			group: "eu",
			call: func() error {
				_, err := sources.UpdateSource(ctx, connect.NewRequest(&pipelinev1.UpdateSourceRequest{
					Id: source.ID.String(), Config: config, ExecutorGroup: new("eu"),
				}))

				return err
			},
		},
		{
			name:  "created destination is checked in the requested group",
			group: "eu",
			call: func() error {
				_, err := destinations.CreateDestination(ctx, connect.NewRequest(&pipelinev1.CreateDestinationRequest{
					Name: "d", ManagedConnectorId: connector.ID.String(), Config: config, ExecutorGroup: "eu",
				}))

				return err
			},
		},
		{
			name:  "updated destination is checked in its own group",
			group: "us",
			call: func() error {
				_, err := destinations.UpdateDestination(ctx, connect.NewRequest(&pipelinev1.UpdateDestinationRequest{
					Id: destination.ID.String(), Config: config,
				}))

				return err
			},
		},
		{
			name:  "destination moved with a new config is checked in the target group",
			group: "eu",
			call: func() error {
				_, err := destinations.UpdateDestination(ctx, connect.NewRequest(&pipelinev1.UpdateDestinationRequest{
					Id: destination.ID.String(), Config: config, ExecutorGroup: new("eu"),
				}))

				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var noExecutor *pipelineservice.NoLiveExecutorError

			require.ErrorAs(t, test.call(), &noExecutor)
			require.Equal(t, test.group, noExecutor.Group)
		})
	}
}
