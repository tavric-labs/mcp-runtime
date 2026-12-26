package imagecache

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestParseDockerfileBases(t *testing.T) {
	df := `# comment
ARG BASE=golang:1.27
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
RUN echo hi
FROM node:22 as frontend
from build AS again
FROM scratch
FROM ${BASE}
FROM \
  --platform=linux/amd64 \
  gcr.io/distroless/static-debian12@sha256:abc AS final
COPY --from=frontend /a /b
FROM frontend
`
	got := parseDockerfileBases(df)
	want := []string{"golang:1.27.5", "node:22", "${BASE}", "gcr.io/distroless/static-debian12@sha256:abc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bases = %v, want %v", got, want)
	}
}

func setClock(t *testing.T, at time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
}

func registryFixture(t *testing.T, dockerfile string) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), dockerfile)
	return root
}

func TestFloatingBaseHashRotatesWeekly(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	root := registryFixture(t, "FROM registry:2.8.3\n")
	setClock(t, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)) // Monday, week 52
	sameWeekA, err := ContentHash(root, "e2e-registry")
	if err != nil {
		t.Fatal(err)
	}
	setClock(t, time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC)) // Sunday, same ISO week
	sameWeekB, _ := ContentHash(root, "e2e-registry")
	if sameWeekA != sameWeekB {
		t.Fatalf("same ISO week changed hash: %s vs %s", sameWeekA, sameWeekB)
	}
	setClock(t, time.Date(2026, 12, 28, 0, 0, 1, 0, time.UTC)) // next week
	nextWeek, _ := ContentHash(root, "e2e-registry")
	if nextWeek == sameWeekA {
		t.Fatal("floating base hash did not change in the next week")
	}
}

func TestFloatingBaseEpochEnvOverridesClock(t *testing.T) {
	root := registryFixture(t, "FROM registry:2.8.3\n")
	t.Setenv(baseEpochEnv, "e1")
	setClock(t, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC))
	a, _ := ContentHash(root, "e2e-registry")
	setClock(t, time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC))
	b, _ := ContentHash(root, "e2e-registry")
	if a != b {
		t.Fatalf("explicit epoch must ignore the clock: %s vs %s", a, b)
	}
	t.Setenv(baseEpochEnv, "e2")
	c, _ := ContentHash(root, "e2e-registry")
	if c == a {
		t.Fatal("changing the epoch override did not change the hash")
	}
}

func TestDigestPinnedHashStableAcrossWeeks(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	root := registryFixture(t, "FROM registry@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\nFROM scratch\n")
	setClock(t, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
	a, err := ContentHash(root, "e2e-registry")
	if err != nil {
		t.Fatal(err)
	}
	setClock(t, time.Date(2027, 3, 3, 0, 0, 0, 0, time.UTC))
	b, _ := ContentHash(root, "e2e-registry")
	if a != b {
		t.Fatalf("digest-pinned hash changed across weeks: %s vs %s", a, b)
	}
	t.Setenv(baseEpochEnv, "other")
	if c, _ := ContentHash(root, "e2e-registry"); c != a {
		t.Fatalf("digest-pinned hash must ignore the epoch override: %s vs %s", c, a)
	}
}

func TestMixedPinnedAndFloatingBaseRotates(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	root := registryFixture(t, "FROM golang:1.27 AS b\nFROM registry@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n")
	setClock(t, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
	a, _ := ContentHash(root, "e2e-registry")
	setClock(t, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
	b, _ := ContentHash(root, "e2e-registry")
	if a == b {
		t.Fatal("any floating base must rotate the hash")
	}
}
