package platforminternal

import (
	"context"
	"database/sql"
	"time"

	"mcp-platform-api/internal/teamintent"
	"mcp-runtime/pkg/apikit"
)

type teamIntentFakeStore struct {
	fakeStore
	intents        map[string]apikit.TeamNamespaceIntent
	fenceEpochs    map[string]int64
	observerEpochs map[string]int64
	disabled       bool
	receiptErr     error
	observationErr error
}

func (f *teamIntentFakeStore) ListTeamIntents(context.Context) ([]apikit.TeamNamespaceIntent, error) {
	if f.disabled {
		return nil, teamintent.ErrDisabled
	}
	out := make([]apikit.TeamNamespaceIntent, 0, len(f.intents))
	for _, item := range f.intents {
		out = append(out, item)
	}
	return out, nil
}

func (f *teamIntentFakeStore) GetTeamIntent(_ context.Context, teamID string) (apikit.TeamNamespaceIntent, bool, error) {
	if f.disabled {
		return apikit.TeamNamespaceIntent{}, false, teamintent.ErrDisabled
	}
	item, ok := f.intents[teamID]
	return item, ok, nil
}

func (f *teamIntentFakeStore) ClaimTeamIntentFence(_ context.Context, teamID, workerID string) (apikit.TeamIntentFenceResponse, error) {
	if f.disabled {
		return apikit.TeamIntentFenceResponse{}, teamintent.ErrDisabled
	}
	item, ok := f.intents[teamID]
	if !ok {
		return apikit.TeamIntentFenceResponse{}, sql.ErrNoRows
	}
	if f.fenceEpochs == nil {
		f.fenceEpochs = map[string]int64{}
	}
	f.fenceEpochs[teamID]++
	epoch := f.fenceEpochs[teamID]
	item.Receipt = &apikit.TeamNamespaceReceipt{
		FenceEpoch:  epoch,
		FenceHolder: workerID,
		UpdatedAt:   time.Now().UTC(),
	}
	f.intents[teamID] = item
	return apikit.TeamIntentFenceResponse{FenceEpoch: epoch, Intent: item}, nil
}

func (f *teamIntentFakeStore) RecordTeamIntentReceipt(_ context.Context, teamID string, req apikit.TeamIntentReceiptRequest) (apikit.TeamNamespaceReceipt, error) {
	if f.disabled {
		return apikit.TeamNamespaceReceipt{}, teamintent.ErrDisabled
	}
	if f.receiptErr != nil {
		return apikit.TeamNamespaceReceipt{}, f.receiptErr
	}
	if _, ok := f.intents[teamID]; !ok {
		return apikit.TeamNamespaceReceipt{}, sql.ErrNoRows
	}
	if req.FenceEpoch != f.fenceEpochs[teamID] {
		return apikit.TeamNamespaceReceipt{}, teamintent.ErrStaleReceipt
	}
	now := time.Now().UTC()
	receipt := apikit.TeamNamespaceReceipt{
		FenceEpoch:        req.FenceEpoch,
		FenceHolder:       req.WorkerID,
		AppliedRevisionID: req.DesiredRevisionID,
		Outcome:           req.Outcome,
		NamespaceUID:      req.NamespaceUID,
		Attempt:           req.Attempt,
		WorkerID:          req.WorkerID,
		LastErrorClass:    req.LastErrorClass,
		LastError:         req.LastError,
		AppliedAt:         &now,
		UpdatedAt:         now,
	}
	item := f.intents[teamID]
	item.Receipt = &receipt
	f.intents[teamID] = item
	return receipt, nil
}

func (f *teamIntentFakeStore) ClaimTeamIntentObserverLease(_ context.Context, clusterKey, observerID string) (apikit.TeamIntentObserverLeaseResponse, error) {
	if f.disabled {
		return apikit.TeamIntentObserverLeaseResponse{}, teamintent.ErrDisabled
	}
	if clusterKey == "" {
		clusterKey = "default"
	}
	if f.observerEpochs == nil {
		f.observerEpochs = map[string]int64{}
	}
	f.observerEpochs[clusterKey]++
	return apikit.TeamIntentObserverLeaseResponse{
		ClusterKey:    clusterKey,
		ObserverID:    observerID,
		ObserverEpoch: f.observerEpochs[clusterKey],
	}, nil
}

func (f *teamIntentFakeStore) RecordTeamIntentObservation(_ context.Context, teamID string, req apikit.TeamIntentObservationRequest) (apikit.TeamNamespaceObservation, error) {
	if f.disabled {
		return apikit.TeamNamespaceObservation{}, teamintent.ErrDisabled
	}
	if f.observationErr != nil {
		return apikit.TeamNamespaceObservation{}, f.observationErr
	}
	if _, ok := f.intents[teamID]; !ok {
		return apikit.TeamNamespaceObservation{}, sql.ErrNoRows
	}
	clusterKey := req.ClusterKey
	if clusterKey == "" {
		clusterKey = "default"
	}
	if req.ObserverEpoch < f.observerEpochs[clusterKey] {
		return apikit.TeamNamespaceObservation{}, teamintent.ErrStaleObservation
	}
	now := time.Now().UTC()
	obs := apikit.TeamNamespaceObservation{
		ObserverID:         req.ObserverID,
		ObserverEpoch:      req.ObserverEpoch,
		ObservedRevisionID: req.ObservedRevisionID,
		NamespaceUID:       req.NamespaceUID,
		Health:             req.Health,
		Reason:             req.Reason,
		Message:            req.Message,
		Conditions:         req.Conditions,
		LastTransitionAt:   now,
		LastVerifiedAt:     now,
		UpdatedAt:          now,
	}
	item := f.intents[teamID]
	item.Observation = &obs
	f.intents[teamID] = item
	return obs, nil
}
