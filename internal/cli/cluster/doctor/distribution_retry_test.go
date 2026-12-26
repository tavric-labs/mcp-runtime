package doctor

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"mcp-runtime/internal/cli/core"
)

// nodeLookups scripts `get nodes` answers and records every node-lookup call.
type nodeLookups struct {
	mu                     sync.Mutex
	kubelet                []mockAnswer // consumed in order; the last repeats
	names                  []mockAnswer
	specs                  []core.ExecSpec // every node-lookup invocation, in order
	kubeletUsed, namesUsed int
}

// unconsumedKubelet reports how many scripted kubelet answers were never asked for.
func (n *nodeLookups) unconsumedKubelet() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.kubeletUsed >= len(n.kubelet) {
		return 0
	}
	return len(n.kubelet) - n.kubeletUsed
}

type mockAnswer struct {
	out string
	err error
}

func (n *nodeLookups) executor() *core.MockExecutor {
	next := func(answers []mockAnswer, used int) mockAnswer {
		if len(answers) == 0 {
			return mockAnswer{}
		}
		if used >= len(answers) {
			return answers[len(answers)-1]
		}
		return answers[used]
	}
	return &core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
		n.mu.Lock()
		defer n.mu.Unlock()
		switch {
		case contains(spec.Args, "current-context"):
			return &core.MockCommand{OutputData: []byte("production")}
		case contains(spec.Args, "jsonpath={.items[*].status.nodeInfo.kubeletVersion}"):
			n.specs = append(n.specs, spec)
			a := next(n.kubelet, n.kubeletUsed)
			n.kubeletUsed++
			return &core.MockCommand{OutputData: []byte(a.out), OutputErr: a.err}
		case contains(spec.Args, "jsonpath={.items[*].metadata.name}"):
			n.specs = append(n.specs, spec)
			a := next(n.names, n.namesUsed)
			n.namesUsed++
			return &core.MockCommand{OutputData: []byte(a.out), OutputErr: a.err}
		}
		return &core.MockCommand{}
	}}
}

func TestDetectDistributionRetriesATransientNodeLookupFailure(t *testing.T) {
	lookups := &nodeLookups{kubelet: []mockAnswer{
		{err: errors.New("context deadline exceeded")},
		{out: "v1.36.4+k3s1"},
	}}
	got := DetectDistribution(core.NewTestKubectlClient(lookups.executor()))
	if got != DistroK3s {
		t.Fatalf("DetectDistribution() = %q after one transient failure, want %q", got, DistroK3s)
	}
}

func TestDetectDistributionLetsNodeLookupsTakeLongerThanTwoSeconds(t *testing.T) {
	lookups := &nodeLookups{kubelet: []mockAnswer{{out: "v1.36.4+k3s1"}}}
	DetectDistribution(core.NewTestKubectlClient(lookups.executor()))
	if len(lookups.specs) == 0 {
		t.Fatal("no node lookup was made")
	}
	var timeout time.Duration
	for _, arg := range lookups.specs[0].Args {
		if value, ok := strings.CutPrefix(arg, "--request-timeout="); ok {
			parsed, err := time.ParseDuration(value)
			if err != nil {
				t.Fatalf("bad --request-timeout %q: %v", value, err)
			}
			timeout = parsed
		}
	}
	if timeout < 5*time.Second {
		t.Fatalf("--request-timeout = %s; a slow API round-trip from a remote runner must not read as a non-k3s cluster", timeout)
	}
}

func TestDetectDistributionDoesNotRetryAnAnsweredLookup(t *testing.T) {
	// The second scripted kubelet answer is a poison value: it would only be
	// consumed if a clean first answer were retried.
	lookups := &nodeLookups{
		kubelet: []mockAnswer{{out: "v1.34.0"}, {err: errors.New("must not be asked")}},
		names:   []mockAnswer{{out: "kind-control-plane"}},
	}
	if got := DetectDistribution(core.NewTestKubectlClient(lookups.executor())); got != DistroKind {
		t.Fatalf("DetectDistribution() = %q, want %q", got, DistroKind)
	}
	if left := lookups.unconsumedKubelet(); left != 1 {
		t.Fatalf("%d scripted kubelet answers left unconsumed, want 1: a clean answer is not retried", left)
	}
}

func TestDetectDistributionGivesUpQuicklyWhenTheAPIIsDown(t *testing.T) {
	down := errors.New("connection refused")
	// Three failures followed by a k3s answer: only unbounded retrying would
	// ever reach the answer and misreport the distribution.
	lookups := &nodeLookups{
		kubelet: []mockAnswer{{err: down}, {err: down}, {err: down}, {out: "v1.36.4+k3s1"}},
		names:   []mockAnswer{{err: down}},
	}
	if got := DetectDistribution(core.NewTestKubectlClient(lookups.executor())); got != DistroGeneric {
		t.Fatalf("DetectDistribution() = %q with the API down, want %q", got, DistroGeneric)
	}
	// The one explicit retry bound: a down API must not be asked more than
	// three times (each ask can block for the request timeout).
	if left := lookups.unconsumedKubelet(); left < 1 {
		t.Fatalf("every scripted kubelet answer was consumed (%d lookups): retries against a down API are unbounded", len(lookups.specs))
	}
}
