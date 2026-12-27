package teamintent

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestClaimObserverLeaseNormalizesIdentityAndReturnsEpoch(t *testing.T) {
	tests := []struct {
		name, clusterKey, observerID string
		wantCluster, wantObserver    string
	}{
		{"explicit cluster", "  east ", "  obs-a ", "east", "obs-a"},
		{"blank cluster falls back to the default key", "   ", "obs-a", "default", "obs-a"},
		{"empty cluster falls back to the default key", "", "obs-a", "default", "obs-a"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, mock := newMockWriter(t)
			mock.ExpectQuery(`INSERT INTO team_intent.observer_lease`).
				WithArgs(tc.wantCluster, tc.wantObserver).
				WillReturnRows(sqlmock.NewRows([]string{"observer_epoch"}).AddRow(int64(7)))

			got, err := w.ClaimObserverLease(context.Background(), tc.clusterKey, tc.observerID)
			if err != nil {
				t.Fatal(err)
			}
			if got.ClusterKey != tc.wantCluster || got.ObserverID != tc.wantObserver || got.ObserverEpoch != 7 {
				t.Fatalf("lease = %+v", got)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClaimObserverLeasePropagatesDatabaseError(t *testing.T) {
	w, mock := newMockWriter(t)
	boom := errors.New("connection reset")
	mock.ExpectQuery(`INSERT INTO team_intent.observer_lease`).WillReturnError(boom)
	got, err := w.ClaimObserverLease(context.Background(), "default", "obs-a")
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the database error", err)
	}
	if got.ObserverEpoch != 0 || got.ObserverID != "" {
		t.Fatalf("failed claim returned a lease: %+v", got)
	}
}
