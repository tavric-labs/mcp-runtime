package platforminternal

import (
	"context"
	"database/sql"

	"mcp-platform-api/internal/workloadintent"
	"mcp-runtime/pkg/apikit"
)

type stubWorkloadIntentStore struct {
	fakeStore
	disabled       bool
	server         apikit.ServerIntent
	deployment     apikit.DeploymentIntent
	publication    apikit.ImagePublicationIntent
	restart        apikit.RestartOperationIntent
	receiptErr     error
	observationErr error
	beginPubErr    error
	leaseEpoch     int64
}

func (s *stubWorkloadIntentStore) ClaimWorkloadObserverLease(_ context.Context, clusterKey, observerID string) (apikit.WorkloadObserverLeaseResponse, error) {
	if s.disabled {
		return apikit.WorkloadObserverLeaseResponse{}, workloadintent.ErrDisabled
	}
	s.leaseEpoch++
	if clusterKey == "" {
		clusterKey = "default"
	}
	return apikit.WorkloadObserverLeaseResponse{ClusterKey: clusterKey, ObserverID: observerID, ObserverEpoch: s.leaseEpoch}, nil
}
func (s *stubWorkloadIntentStore) ListServerIntents(context.Context) ([]apikit.ServerIntent, error) {
	if s.disabled {
		return nil, workloadintent.ErrDisabled
	}
	return []apikit.ServerIntent{s.server}, nil
}
func (s *stubWorkloadIntentStore) GetServerIntent(_ context.Context, id string) (apikit.ServerIntent, bool, error) {
	if s.disabled {
		return apikit.ServerIntent{}, false, workloadintent.ErrDisabled
	}
	if id != s.server.ServerID {
		return apikit.ServerIntent{}, false, nil
	}
	return s.server, true, nil
}
func (s *stubWorkloadIntentStore) UpsertServerIntent(_ context.Context, req apikit.ServerIntentUpsertRequest) (apikit.ServerIntent, error) {
	if s.disabled {
		return apikit.ServerIntent{}, workloadintent.ErrDisabled
	}
	s.server = apikit.ServerIntent{ServerID: req.ServerID, Namespace: req.Namespace, Name: req.Name, DesiredRevisionID: "rev-1", Lifecycle: apikit.ServerLifecycleActive}
	return s.server, nil
}
func (s *stubWorkloadIntentStore) RetireServerIntent(_ context.Context, id string, req apikit.ServerIntentRetireRequest) (apikit.ServerIntent, error) {
	if s.disabled {
		return apikit.ServerIntent{}, workloadintent.ErrDisabled
	}
	if id != s.server.ServerID {
		return apikit.ServerIntent{}, sql.ErrNoRows
	}
	s.server.Lifecycle = apikit.ServerLifecycleRetiring
	s.server.TargetCRUID = req.TargetCRUID
	return s.server, nil
}
func (s *stubWorkloadIntentStore) ClaimServerIntentFence(_ context.Context, id, _ string) (apikit.ServerIntentFenceResponse, error) {
	if s.disabled {
		return apikit.ServerIntentFenceResponse{}, workloadintent.ErrDisabled
	}
	if id != s.server.ServerID {
		return apikit.ServerIntentFenceResponse{}, sql.ErrNoRows
	}
	return apikit.ServerIntentFenceResponse{FenceEpoch: 1, Intent: s.server}, nil
}
func (s *stubWorkloadIntentStore) RecordServerRetirementCheckpoint(_ context.Context, _ string, req apikit.ServerRetirementCheckpointRequest) (apikit.ServerIntent, error) {
	if s.disabled {
		return apikit.ServerIntent{}, workloadintent.ErrDisabled
	}
	s.server.RetirementCheckpoints = req.Checkpoints
	return s.server, nil
}
func (s *stubWorkloadIntentStore) RecordServerIntentReceipt(_ context.Context, _ string, req apikit.ServerIntentReceiptRequest) (apikit.WorkloadExecutionReceipt, error) {
	if s.disabled {
		return apikit.WorkloadExecutionReceipt{}, workloadintent.ErrDisabled
	}
	if s.receiptErr != nil {
		return apikit.WorkloadExecutionReceipt{}, s.receiptErr
	}
	return apikit.WorkloadExecutionReceipt{FenceEpoch: req.FenceEpoch, AppliedRevisionID: req.DesiredRevisionID, Outcome: req.Outcome}, nil
}
func (s *stubWorkloadIntentStore) RecordServerIntentObservation(_ context.Context, _ string, req apikit.ServerIntentObservationRequest) (apikit.WorkloadStatusObservation, error) {
	if s.disabled {
		return apikit.WorkloadStatusObservation{}, workloadintent.ErrDisabled
	}
	if s.observationErr != nil {
		return apikit.WorkloadStatusObservation{}, s.observationErr
	}
	return apikit.WorkloadStatusObservation{ObserverEpoch: req.ObserverEpoch, Health: req.Health}, nil
}

func (s *stubWorkloadIntentStore) ListDeploymentIntents(context.Context) ([]apikit.DeploymentIntent, error) {
	return []apikit.DeploymentIntent{s.deployment}, nil
}
func (s *stubWorkloadIntentStore) GetDeploymentIntent(_ context.Context, id string) (apikit.DeploymentIntent, bool, error) {
	return s.deployment, id == s.deployment.DeploymentID, nil
}
func (s *stubWorkloadIntentStore) UpsertDeploymentIntent(_ context.Context, req apikit.DeploymentIntentUpsertRequest) (apikit.DeploymentIntent, error) {
	s.deployment = apikit.DeploymentIntent{DeploymentID: req.DeploymentID, Namespace: req.Namespace, Name: req.Name, Image: req.Image, DesiredRevisionID: "rev-dep-1"}
	return s.deployment, nil
}
func (s *stubWorkloadIntentStore) DeleteDeploymentIntent(_ context.Context, _ string, _ apikit.DeploymentIntentDeleteRequest) (apikit.DeploymentIntent, error) {
	s.deployment.Deleted = true
	return s.deployment, nil
}
func (s *stubWorkloadIntentStore) ClaimDeploymentIntentFence(_ context.Context, _ string, _ string) (apikit.DeploymentIntentFenceResponse, error) {
	return apikit.DeploymentIntentFenceResponse{FenceEpoch: 1, Intent: s.deployment}, nil
}
func (s *stubWorkloadIntentStore) RecordDeploymentIntentReceipt(_ context.Context, _ string, req apikit.DeploymentIntentReceiptRequest) (apikit.WorkloadExecutionReceipt, error) {
	return apikit.WorkloadExecutionReceipt{FenceEpoch: req.FenceEpoch, Outcome: req.Outcome}, nil
}
func (s *stubWorkloadIntentStore) RecordDeploymentIntentObservation(_ context.Context, _ string, req apikit.DeploymentIntentObservationRequest) (apikit.WorkloadStatusObservation, error) {
	return apikit.WorkloadStatusObservation{ObserverEpoch: req.ObserverEpoch, Health: req.Health}, nil
}

func (s *stubWorkloadIntentStore) ListImagePublicationIntents(context.Context) ([]apikit.ImagePublicationIntent, error) {
	return []apikit.ImagePublicationIntent{s.publication}, nil
}
func (s *stubWorkloadIntentStore) GetImagePublicationIntent(_ context.Context, id string) (apikit.ImagePublicationIntent, bool, error) {
	return s.publication, id == s.publication.PublicationID, nil
}
func (s *stubWorkloadIntentStore) BeginImagePublication(_ context.Context, req apikit.ImagePublicationBeginRequest) (apikit.ImagePublicationIntent, error) {
	if s.beginPubErr != nil {
		return apikit.ImagePublicationIntent{}, s.beginPubErr
	}
	s.publication = apikit.ImagePublicationIntent{PublicationID: req.PublicationID, Namespace: req.Namespace, Registry: req.Registry, Repository: req.Repository, Tag: req.Tag, UploadState: apikit.ImageUploadStateUploading, Status: apikit.ImagePublicationStatusUploading}
	return s.publication, nil
}
func (s *stubWorkloadIntentStore) FinalizeImagePublication(_ context.Context, _ string, req apikit.ImagePublicationFinalizeRequest) (apikit.ImagePublicationIntent, error) {
	s.publication.UploadState = apikit.ImageUploadStateFinalized
	s.publication.Status = apikit.ImagePublicationStatusQueued
	s.publication.ArtifactRef = req.ArtifactRef
	return s.publication, nil
}
func (s *stubWorkloadIntentStore) AbortImagePublication(_ context.Context, _ string, _ apikit.ImagePublicationAbortRequest) (apikit.ImagePublicationIntent, error) {
	s.publication.UploadState = apikit.ImageUploadStateAborted
	s.publication.Status = apikit.ImagePublicationStatusAborted
	return s.publication, nil
}
func (s *stubWorkloadIntentStore) ClaimImagePublicationFence(_ context.Context, _ string, _ string) (apikit.ImagePublicationFenceResponse, error) {
	return apikit.ImagePublicationFenceResponse{FenceEpoch: 1, Intent: s.publication}, nil
}
func (s *stubWorkloadIntentStore) RecordImagePublicationReceipt(_ context.Context, _ string, req apikit.ImagePublicationReceiptRequest) (apikit.WorkloadExecutionReceipt, error) {
	return apikit.WorkloadExecutionReceipt{FenceEpoch: req.FenceEpoch, Outcome: req.Outcome}, nil
}

func (s *stubWorkloadIntentStore) ListRestartOperationIntents(context.Context) ([]apikit.RestartOperationIntent, error) {
	return []apikit.RestartOperationIntent{s.restart}, nil
}
func (s *stubWorkloadIntentStore) GetRestartOperationIntent(_ context.Context, id string) (apikit.RestartOperationIntent, bool, error) {
	return s.restart, id == s.restart.OperationID, nil
}
func (s *stubWorkloadIntentStore) CreateRestartOperation(_ context.Context, req apikit.RestartOperationCreateRequest) (apikit.RestartOperationIntent, error) {
	s.restart = apikit.RestartOperationIntent{OperationID: req.OperationID, RequestedBy: req.RequestedBy, TargetComponents: req.TargetComponents, RestartedAt: "2026-11-25T13:00:00Z", Status: apikit.RestartStatusQueued}
	return s.restart, nil
}
func (s *stubWorkloadIntentStore) ClaimRestartOperationFence(_ context.Context, _ string, _ string) (apikit.RestartOperationFenceResponse, error) {
	return apikit.RestartOperationFenceResponse{FenceEpoch: 1, Intent: s.restart}, nil
}
func (s *stubWorkloadIntentStore) RecordRestartComponentCheckpoint(_ context.Context, _ string, req apikit.RestartComponentCheckpointRequest) (apikit.RestartOperationIntent, error) {
	if s.restart.ComponentCheckpoints == nil {
		s.restart.ComponentCheckpoints = map[string]apikit.ComponentRestartCheckpoint{}
	}
	s.restart.ComponentCheckpoints[req.Checkpoint.Component] = req.Checkpoint
	return s.restart, nil
}
func (s *stubWorkloadIntentStore) RecordRestartOperationReceipt(_ context.Context, _ string, req apikit.RestartOperationReceiptRequest) (apikit.WorkloadExecutionReceipt, error) {
	return apikit.WorkloadExecutionReceipt{FenceEpoch: req.FenceEpoch, Outcome: req.Outcome}, nil
}
