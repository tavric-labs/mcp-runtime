package platforminternal

import (
	"context"
	"database/sql"
	"time"

	"mcp-platform-api/internal/accessintent"
	"mcp-runtime/pkg/apikit"
)

type accessIntentFakeStore struct {
	fakeStore
	disabled       bool
	grants         map[string]apikit.GrantIntent
	grantEpochs    map[string]int64
	enrollments    map[string]apikit.EnrollmentIntent
	enrollEpochs   map[string]int64
	cleanups       map[string]apikit.AgentCleanupIntent
	cleanupEpochs  map[string]int64
	observerEpochs map[string]int64
	activateErr    error
}

func (f *accessIntentFakeStore) ListGrantIntents(context.Context) ([]apikit.GrantIntent, error) {
	if f.disabled {
		return nil, accessintent.ErrDisabled
	}
	out := make([]apikit.GrantIntent, 0, len(f.grants))
	for _, g := range f.grants {
		out = append(out, g)
	}
	return out, nil
}

func (f *accessIntentFakeStore) UpsertGrantIntent(_ context.Context, req apikit.GrantIntentUpsertRequest) (apikit.GrantIntent, error) {
	if f.disabled {
		return apikit.GrantIntent{}, accessintent.ErrDisabled
	}
	if f.grants == nil {
		f.grants = map[string]apikit.GrantIntent{}
	}
	id := req.GrantID
	if id == "" {
		id = "grant-1"
	}
	now := time.Now().UTC()
	item := apikit.GrantIntent{
		GrantID:           id,
		Namespace:         req.Namespace,
		Name:              req.Name,
		TeamID:            req.TeamID,
		ServerName:        req.ServerName,
		ServerUID:         req.ServerUID,
		Subject:           req.Subject,
		SpecJSON:          req.SpecJSON,
		DesiredRevisionID: "rev-1",
		State:             apikit.GrantIntentStateActive,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	item.GatewayPropagation = apikit.ComputeGrantGatewayPropagation(item.State, item.DesiredRevisionID, item.RevocationCommittedAt, item.Receipt, item.Observation)
	f.grants[id] = item
	return item, nil
}

func (f *accessIntentFakeStore) GetGrantIntent(_ context.Context, grantID string) (apikit.GrantIntent, bool, error) {
	if f.disabled {
		return apikit.GrantIntent{}, false, accessintent.ErrDisabled
	}
	item, ok := f.grants[grantID]
	return item, ok, nil
}

func (f *accessIntentFakeStore) RevokeGrantIntent(_ context.Context, grantID string, deleteGrant bool) (apikit.GrantIntent, error) {
	if f.disabled {
		return apikit.GrantIntent{}, accessintent.ErrDisabled
	}
	item, ok := f.grants[grantID]
	if !ok {
		return apikit.GrantIntent{}, sql.ErrNoRows
	}
	now := time.Now().UTC()
	item.State = apikit.GrantIntentStateRevoked
	if deleteGrant {
		item.State = apikit.GrantIntentStateDeleted
	}
	item.DesiredRevisionID = "rev-2"
	item.RevocationCommittedAt = &now
	item.UpdatedAt = now
	item.GatewayPropagation = apikit.ComputeGrantGatewayPropagation(item.State, item.DesiredRevisionID, item.RevocationCommittedAt, item.Receipt, item.Observation)
	f.grants[grantID] = item
	return item, nil
}

func (f *accessIntentFakeStore) ClaimGrantIntentFence(_ context.Context, grantID, workerID string) (apikit.GrantIntentFenceResponse, error) {
	if f.disabled {
		return apikit.GrantIntentFenceResponse{}, accessintent.ErrDisabled
	}
	item, ok := f.grants[grantID]
	if !ok {
		return apikit.GrantIntentFenceResponse{}, sql.ErrNoRows
	}
	if f.grantEpochs == nil {
		f.grantEpochs = map[string]int64{}
	}
	f.grantEpochs[grantID]++
	epoch := f.grantEpochs[grantID]
	item.Receipt = &apikit.GrantReceipt{FenceEpoch: epoch, FenceHolder: workerID, UpdatedAt: time.Now().UTC()}
	f.grants[grantID] = item
	return apikit.GrantIntentFenceResponse{FenceEpoch: epoch, Intent: item}, nil
}

func (f *accessIntentFakeStore) RecordGrantIntentReceipt(_ context.Context, grantID string, req apikit.GrantIntentReceiptRequest) (apikit.GrantReceipt, error) {
	if f.disabled {
		return apikit.GrantReceipt{}, accessintent.ErrDisabled
	}
	item, ok := f.grants[grantID]
	if !ok {
		return apikit.GrantReceipt{}, sql.ErrNoRows
	}
	if req.FenceEpoch != f.grantEpochs[grantID] || req.DesiredRevisionID != item.DesiredRevisionID {
		return apikit.GrantReceipt{}, accessintent.ErrStaleReceipt
	}
	now := time.Now().UTC()
	receipt := apikit.GrantReceipt{
		FenceEpoch:        req.FenceEpoch,
		FenceHolder:       req.WorkerID,
		AppliedRevisionID: req.DesiredRevisionID,
		TargetUID:         req.TargetUID,
		TargetGeneration:  req.TargetGeneration,
		SpecDigest:        req.SpecDigest,
		Outcome:           req.Outcome,
		WorkerID:          req.WorkerID,
		AppliedAt:         &now,
		UpdatedAt:         now,
	}
	item.Receipt = &receipt
	f.grants[grantID] = item
	return receipt, nil
}

func (f *accessIntentFakeStore) RecordGrantIntentObservation(_ context.Context, grantID string, req apikit.GrantIntentObservationRequest) (apikit.GrantObservation, error) {
	if f.disabled {
		return apikit.GrantObservation{}, accessintent.ErrDisabled
	}
	item, ok := f.grants[grantID]
	if !ok {
		return apikit.GrantObservation{}, sql.ErrNoRows
	}
	ck := req.ClusterKey
	if ck == "" {
		ck = "default"
	}
	if req.ObserverEpoch < f.observerEpochs[ck] {
		return apikit.GrantObservation{}, accessintent.ErrStaleObservation
	}
	now := time.Now().UTC()
	obs := apikit.GrantObservation{
		ObserverID:           req.ObserverID,
		ObserverEpoch:        req.ObserverEpoch,
		ObservedRevisionID:   req.ObservedRevisionID,
		TargetUID:            req.TargetUID,
		Health:               req.Health,
		PropagationStatus:    req.PropagationStatus,
		ServingReplicas:      req.ServingReplicas,
		AcknowledgedReplicas: req.AcknowledgedReplicas,
		GatewayEvidence:      req.GatewayEvidence,
		LastTransitionAt:     now,
		LastVerifiedAt:       now,
		UpdatedAt:            now,
	}
	item.Observation = &obs
	f.grants[grantID] = item
	return obs, nil
}

func (f *accessIntentFakeStore) ListEnrollmentIntents(context.Context) ([]apikit.EnrollmentIntent, error) {
	if f.disabled {
		return nil, accessintent.ErrDisabled
	}
	out := make([]apikit.EnrollmentIntent, 0, len(f.enrollments))
	for _, e := range f.enrollments {
		out = append(out, e)
	}
	return out, nil
}

func (f *accessIntentFakeStore) CreateEnrollmentIntent(_ context.Context, req apikit.EnrollmentIntentCreateRequest) (apikit.EnrollmentIntent, bool, error) {
	if f.disabled {
		return apikit.EnrollmentIntent{}, false, accessintent.ErrDisabled
	}
	if f.enrollments == nil {
		f.enrollments = map[string]apikit.EnrollmentIntent{}
	}
	for _, existing := range f.enrollments {
		if existing.SessionUID == req.SessionUID && existing.ServerUID == req.ServerUID && existing.CSRSHA256 == req.CSRSHA256 {
			return existing, false, nil
		}
	}
	now := time.Now().UTC()
	item := apikit.EnrollmentIntent{
		OperationID:            "op-1",
		SessionUID:             req.SessionUID,
		ServerUID:              req.ServerUID,
		AgentID:                req.AgentID,
		Namespace:              req.Namespace,
		SessionName:            req.SessionName,
		CSRSHA256:              req.CSRSHA256,
		DesiredRevisionID:      "rev-e1",
		State:                  apikit.EnrollmentStatePending,
		CertificateRequestName: accessintent.DeterministicCertificateRequestName(req.SessionUID, req.ServerUID, req.CSRSHA256),
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	f.enrollments[item.OperationID] = item
	return item, true, nil
}

func (f *accessIntentFakeStore) GetEnrollmentIntent(_ context.Context, opID string) (apikit.EnrollmentIntent, bool, error) {
	if f.disabled {
		return apikit.EnrollmentIntent{}, false, accessintent.ErrDisabled
	}
	item, ok := f.enrollments[opID]
	return item, ok, nil
}

func (f *accessIntentFakeStore) ClaimEnrollmentIntentFence(_ context.Context, opID, workerID string) (apikit.EnrollmentIntentFenceResponse, error) {
	if f.disabled {
		return apikit.EnrollmentIntentFenceResponse{}, accessintent.ErrDisabled
	}
	item, ok := f.enrollments[opID]
	if !ok {
		return apikit.EnrollmentIntentFenceResponse{}, sql.ErrNoRows
	}
	if f.enrollEpochs == nil {
		f.enrollEpochs = map[string]int64{}
	}
	f.enrollEpochs[opID]++
	epoch := f.enrollEpochs[opID]
	return apikit.EnrollmentIntentFenceResponse{FenceEpoch: epoch, Intent: item}, nil
}

func (f *accessIntentFakeStore) RecordEnrollmentIntentReceipt(_ context.Context, opID string, req apikit.EnrollmentIntentReceiptRequest) (apikit.EnrollmentReceipt, error) {
	if f.disabled {
		return apikit.EnrollmentReceipt{}, accessintent.ErrDisabled
	}
	item, ok := f.enrollments[opID]
	if !ok {
		return apikit.EnrollmentReceipt{}, sql.ErrNoRows
	}
	if req.FenceEpoch != f.enrollEpochs[opID] || req.DesiredRevisionID != item.DesiredRevisionID {
		return apikit.EnrollmentReceipt{}, accessintent.ErrStaleReceipt
	}
	return apikit.EnrollmentReceipt{
		FenceEpoch:             req.FenceEpoch,
		AppliedRevisionID:      req.DesiredRevisionID,
		CertificateRequestName: item.CertificateRequestName,
		CertificateRequestUID:  req.CertificateRequestUID,
		Outcome:                req.Outcome,
		WorkerID:               req.WorkerID,
		UpdatedAt:              time.Now().UTC(),
	}, nil
}

func (f *accessIntentFakeStore) ActivateEnrollmentIntent(_ context.Context, opID string, req apikit.EnrollmentIntentActivateRequest) (apikit.EnrollmentIntent, error) {
	if f.disabled {
		return apikit.EnrollmentIntent{}, accessintent.ErrDisabled
	}
	if f.activateErr != nil {
		return apikit.EnrollmentIntent{}, f.activateErr
	}
	item, ok := f.enrollments[opID]
	if !ok {
		return apikit.EnrollmentIntent{}, sql.ErrNoRows
	}
	if req.FenceEpoch != f.enrollEpochs[opID] || req.DesiredRevisionID != item.DesiredRevisionID {
		return apikit.EnrollmentIntent{}, accessintent.ErrStaleReceipt
	}
	now := time.Now().UTC()
	item.State = apikit.EnrollmentStateActivated
	item.ActivatedAt = &now
	f.enrollments[opID] = item
	return item, nil
}

func (f *accessIntentFakeStore) GetAgentCleanupIntent(_ context.Context, agentID string) (apikit.AgentCleanupIntent, bool, error) {
	if f.disabled {
		return apikit.AgentCleanupIntent{}, false, accessintent.ErrDisabled
	}
	item, ok := f.cleanups[agentID]
	return item, ok, nil
}

func (f *accessIntentFakeStore) ClaimAgentCleanupIntentFence(_ context.Context, agentID, workerID string) (apikit.AgentCleanupFenceResponse, error) {
	if f.disabled {
		return apikit.AgentCleanupFenceResponse{}, accessintent.ErrDisabled
	}
	item, ok := f.cleanups[agentID]
	if !ok {
		return apikit.AgentCleanupFenceResponse{}, sql.ErrNoRows
	}
	if f.cleanupEpochs == nil {
		f.cleanupEpochs = map[string]int64{}
	}
	f.cleanupEpochs[agentID]++
	return apikit.AgentCleanupFenceResponse{FenceEpoch: f.cleanupEpochs[agentID], Intent: item}, nil
}

func (f *accessIntentFakeStore) RecordAgentCleanupIntentReceipt(_ context.Context, agentID string, req apikit.AgentCleanupReceiptRequest) (apikit.AgentCleanupReceipt, error) {
	if f.disabled {
		return apikit.AgentCleanupReceipt{}, accessintent.ErrDisabled
	}
	item, ok := f.cleanups[agentID]
	if !ok {
		return apikit.AgentCleanupReceipt{}, sql.ErrNoRows
	}
	if req.FenceEpoch != f.cleanupEpochs[agentID] || req.DesiredRevisionID != item.DesiredRevisionID {
		return apikit.AgentCleanupReceipt{}, accessintent.ErrStaleReceipt
	}
	return apikit.AgentCleanupReceipt{
		FenceEpoch:        req.FenceEpoch,
		AppliedRevisionID: req.DesiredRevisionID,
		Outcome:           req.Outcome,
		WorkerID:          req.WorkerID,
		UpdatedAt:         time.Now().UTC(),
	}, nil
}

func (f *accessIntentFakeStore) ClaimAccessIntentObserverLease(_ context.Context, clusterKey, observerID string) (apikit.AccessIntentObserverLeaseResponse, error) {
	if f.disabled {
		return apikit.AccessIntentObserverLeaseResponse{}, accessintent.ErrDisabled
	}
	if clusterKey == "" {
		clusterKey = "default"
	}
	if f.observerEpochs == nil {
		f.observerEpochs = map[string]int64{}
	}
	f.observerEpochs[clusterKey]++
	return apikit.AccessIntentObserverLeaseResponse{
		ClusterKey:    clusterKey,
		ObserverID:    observerID,
		ObserverEpoch: f.observerEpochs[clusterKey],
	}, nil
}
