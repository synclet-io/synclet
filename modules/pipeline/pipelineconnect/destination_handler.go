package pipelineconnect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pipelinev1 "github.com/synclet-io/synclet/gen/proto/synclet/publicapi/pipeline/v1"
	"github.com/synclet-io/synclet/gen/proto/synclet/publicapi/pipeline/v1/pipelinev1connect"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinedestinations"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinesecrets"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineservice/pipelinetasks"
	"github.com/synclet-io/synclet/pkg/connectutil"
)

// DestinationHandler implements the DestinationService ConnectRPC handler.
type DestinationHandler struct {
	pipelinev1connect.UnimplementedDestinationServiceHandler

	createDestination      *pipelinedestinations.CreateDestination
	updateDestination      *pipelinedestinations.UpdateDestination
	deleteDestination      *pipelinedestinations.DeleteDestination
	getDestination         *pipelinedestinations.GetDestination
	listDestinations       *pipelinedestinations.ListDestinations
	createCheckTask        *pipelinetasks.CreateCheckTask
	waitForTaskResult      *pipelinetasks.WaitForTaskResult
	duplicateDestination   *pipelinedestinations.DuplicateDestination
	connectionCheckTimeout time.Duration
}

// NewDestinationHandler creates a new destination handler.
func NewDestinationHandler(
	createDestination *pipelinedestinations.CreateDestination,
	updateDestination *pipelinedestinations.UpdateDestination,
	deleteDestination *pipelinedestinations.DeleteDestination,
	getDestination *pipelinedestinations.GetDestination,
	listDestinations *pipelinedestinations.ListDestinations,
	createCheckTask *pipelinetasks.CreateCheckTask,
	waitForTaskResult *pipelinetasks.WaitForTaskResult,
	duplicateDestination *pipelinedestinations.DuplicateDestination,
	svcCfg pipelineservice.Config,
) *DestinationHandler {
	return &DestinationHandler{
		createDestination:      createDestination,
		updateDestination:      updateDestination,
		deleteDestination:      deleteDestination,
		getDestination:         getDestination,
		listDestinations:       listDestinations,
		createCheckTask:        createCheckTask,
		waitForTaskResult:      waitForTaskResult,
		duplicateDestination:   duplicateDestination,
		connectionCheckTimeout: svcCfg.ConnectionCheckTimeout,
	}
}

func (h *DestinationHandler) CreateDestination(ctx context.Context, req *connect.Request[pipelinev1.CreateDestinationRequest]) (*connect.Response[pipelinev1.CreateDestinationResponse], error) {
	workspaceID, err := connectutil.RequireWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	if err := connectutil.ValidateStringLengths(
		connectutil.StringValidation{Field: "name", Value: req.Msg.GetName(), MaxLen: connectutil.MaxNameLength},
	); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	managedConnectorID, err := uuid.Parse(req.Msg.GetManagedConnectorId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid managed_connector_id: %w", err))
	}

	config, err := json.Marshal(req.Msg.GetConfig().AsMap())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	// Blocking connection check before persist.
	if err := runConnectionCheck(ctx, h.createCheckTask, h.waitForTaskResult,
		h.connectionCheckTimeout, workspaceID, managedConnectorID, config, req.Msg.GetExecutorGroup()); err != nil {
		return nil, err
	}

	dest, err := h.createDestination.Execute(ctx, pipelinedestinations.CreateDestinationParams{
		WorkspaceID:        workspaceID,
		Name:               req.Msg.GetName(),
		ManagedConnectorID: managedConnectorID,
		Config:             config,
		ExecutorGroup:      req.Msg.GetExecutorGroup(),
	})
	if err != nil {
		return nil, mapError(err)
	}

	return connect.NewResponse(&pipelinev1.CreateDestinationResponse{
		Destination: destinationToProto(dest),
	}), nil
}

func (h *DestinationHandler) UpdateDestination(ctx context.Context, req *connect.Request[pipelinev1.UpdateDestinationRequest]) (*connect.Response[pipelinev1.UpdateDestinationResponse], error) {
	workspaceID, err := connectutil.RequireWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	id, err := uuid.Parse(req.Msg.GetId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	params := pipelinedestinations.UpdateDestinationParams{
		ID:            id,
		WorkspaceID:   workspaceID,
		ExecutorGroup: req.Msg.ExecutorGroup,
	}

	if req.Msg.Name != nil {
		if err := connectutil.ValidateStringLengths(
			connectutil.StringValidation{Field: "name", Value: req.Msg.GetName(), MaxLen: connectutil.MaxNameLength},
		); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}

		params.Name = req.Msg.Name
	}

	if req.Msg.RuntimeConfig != nil {
		if req.Msg.GetRuntimeConfig() != "" {
			if _, err := pipelineservice.DecodeRuntimeConfig(req.Msg.GetRuntimeConfig()); err != nil {
				return nil, mapError(err)
			}
		}

		params.RuntimeConfig = req.Msg.RuntimeConfig
	}

	if req.Msg.GetConfig() != nil {
		config, err := json.Marshal(req.Msg.GetConfig().AsMap())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}

		existingDest, err := h.getDestination.Execute(ctx, pipelinedestinations.GetDestinationParams{
			ID:          id,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return nil, mapError(err)
		}

		mergedConfig, err := pipelinesecrets.MergeMaskedSecrets(existingDest.Config, string(config))
		if err != nil {
			return nil, mapError(err)
		}

		raw := json.RawMessage(mergedConfig)
		params.Config = &raw

		checkGroup := existingDest.ExecutorGroup
		if req.Msg.ExecutorGroup != nil {
			checkGroup = req.Msg.GetExecutorGroup()
		}

		// Blocking connection check before persist.
		if err := runConnectionCheck(ctx, h.createCheckTask, h.waitForTaskResult,
			h.connectionCheckTimeout, workspaceID, existingDest.ManagedConnectorID, raw, checkGroup); err != nil {
			return nil, err
		}
	}

	dest, err := h.updateDestination.Execute(ctx, params)
	if err != nil {
		return nil, mapError(err)
	}

	return connect.NewResponse(&pipelinev1.UpdateDestinationResponse{
		Destination: destinationToProto(dest),
	}), nil
}

func (h *DestinationHandler) DeleteDestination(ctx context.Context, req *connect.Request[pipelinev1.DeleteDestinationRequest]) (*connect.Response[pipelinev1.DeleteDestinationResponse], error) {
	workspaceID, err := connectutil.RequireWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	id, err := uuid.Parse(req.Msg.GetId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	if err := h.deleteDestination.Execute(ctx, pipelinedestinations.DeleteDestinationParams{
		ID:          id,
		WorkspaceID: workspaceID,
	}); err != nil {
		return nil, mapError(err)
	}

	return connect.NewResponse(&pipelinev1.DeleteDestinationResponse{}), nil
}

func (h *DestinationHandler) GetDestination(ctx context.Context, req *connect.Request[pipelinev1.GetDestinationRequest]) (*connect.Response[pipelinev1.GetDestinationResponse], error) {
	workspaceID, err := connectutil.RequireWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	id, err := uuid.Parse(req.Msg.GetId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	dest, err := h.getDestination.Execute(ctx, pipelinedestinations.GetDestinationParams{
		ID:          id,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, mapError(err)
	}

	return connect.NewResponse(&pipelinev1.GetDestinationResponse{
		Destination: destinationToProto(dest),
	}), nil
}

func (h *DestinationHandler) ListDestinations(ctx context.Context, req *connect.Request[pipelinev1.ListDestinationsRequest]) (*connect.Response[pipelinev1.ListDestinationsResponse], error) {
	workspaceID, err := connectutil.RequireWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	dests, err := h.listDestinations.Execute(ctx, pipelinedestinations.ListDestinationsParams{
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, mapError(err)
	}

	protoDests := make([]*pipelinev1.Destination, len(dests))
	for i, d := range dests {
		protoDests[i] = destinationToProto(d)
	}

	paginated, total := paginateSlice(protoDests, req.Msg.GetPageSize(), req.Msg.GetOffset())

	return connect.NewResponse(&pipelinev1.ListDestinationsResponse{
		Destinations: paginated,
		Total:        total,
	}), nil
}

func (h *DestinationHandler) TestDestinationConnection(ctx context.Context, req *connect.Request[pipelinev1.TestDestinationConnectionRequest]) (*connect.Response[pipelinev1.TestDestinationConnectionResponse], error) {
	workspaceID, err := connectutil.RequireWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	params := pipelinetasks.CreateCheckTaskParams{
		WorkspaceID: workspaceID,
	}

	if req.Msg.GetManagedConnectorId() != "" && req.Msg.GetConfig() != nil {
		// Direct config path: test without creating a destination.
		mcID, err := uuid.Parse(req.Msg.GetManagedConnectorId())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid managed_connector_id: %w", err))
		}

		configJSON, err := json.Marshal(req.Msg.GetConfig().AsMap())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid config: %w", err))
		}

		params.ManagedConnectorID = &mcID
		params.Config = configJSON
		params.ExecutorGroup = req.Msg.GetExecutorGroup()
	} else if req.Msg.GetId() != "" {
		// Existing destination path.
		id, err := uuid.Parse(req.Msg.GetId())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}

		params.DestinationID = &id
	} else {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("either id or managed_connector_id+config must be provided"))
	}

	result, err := h.createCheckTask.Execute(ctx, params)
	if err != nil {
		return nil, mapError(err)
	}

	return connect.NewResponse(&pipelinev1.TestDestinationConnectionResponse{
		TaskId: result.TaskID.String(),
	}), nil
}

func destinationToProto(dest *pipelineservice.Destination) *pipelinev1.Destination {
	var config *structpb.Struct

	if dest.Config != "" {
		// Mask secret references before returning to API
		maskedConfig, err := pipelinesecrets.MaskConfigSecrets(dest.Config)
		if err != nil {
			maskedConfig = dest.Config
		}

		var m map[string]any
		if json.Unmarshal([]byte(maskedConfig), &m) == nil {
			config, _ = structpb.NewStruct(m)
		}
	}

	proto := &pipelinev1.Destination{
		Id:                 dest.ID.String(),
		WorkspaceId:        dest.WorkspaceID.String(),
		Name:               dest.Name,
		ManagedConnectorId: dest.ManagedConnectorID.String(),
		ExecutorGroup:      dest.ExecutorGroup,
		Config:             config,
		CreatedAt:          timestamppb.New(dest.CreatedAt),
		UpdatedAt:          timestamppb.New(dest.UpdatedAt),
	}
	if dest.RuntimeConfig != nil {
		proto.RuntimeConfig = dest.RuntimeConfig
	}

	return proto
}

func (h *DestinationHandler) DuplicateDestination(ctx context.Context, req *connect.Request[pipelinev1.DuplicateDestinationRequest]) (*connect.Response[pipelinev1.DuplicateDestinationResponse], error) {
	workspaceID, err := connectutil.RequireWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	id, err := uuid.Parse(req.Msg.GetId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	if err := connectutil.ValidateStringLengths(
		connectutil.StringValidation{Field: "name", Value: req.Msg.GetName(), MaxLen: connectutil.MaxNameLength},
	); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	dest, err := h.duplicateDestination.Execute(ctx, pipelinedestinations.DuplicateDestinationParams{
		ID:            id,
		WorkspaceID:   workspaceID,
		ExecutorGroup: req.Msg.GetExecutorGroup(),
		Name:          req.Msg.GetName(),
	})
	if err != nil {
		return nil, mapError(err)
	}

	return connect.NewResponse(&pipelinev1.DuplicateDestinationResponse{Destination: destinationToProto(dest)}), nil
}
