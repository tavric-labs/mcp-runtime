package doctor

import (
	"strings"
	"testing"
	"time"
)

// steppedClock returns a clock that advances by the next step on every read,
// so each check's start/finish pair yields a scripted duration.
func steppedClock(t *testing.T, steps ...time.Duration) {
	t.Helper()
	orig := doctorNow
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	i := 0
	doctorNow = func() time.Time {
		if i < len(steps) {
			now = now.Add(steps[i])
			i++
		}
		return now
	}
	t.Cleanup(func() { doctorNow = orig })
}

func timedSpecs(names ...string) []doctorCheckSpec {
	specs := []doctorCheckSpec{{Name: "Kubernetes nodes ready", Run: func() DoctorCheck { return DoctorCheck{OK: true, Detail: "ready"} }}}
	for _, name := range names {
		specs = append(specs, doctorCheckSpec{Name: name, Run: func() DoctorCheck { return DoctorCheck{OK: true, Detail: "fine"} }})
	}
	return specs
}

func TestRunDoctorChecksRecordsEachCheckDuration(t *testing.T) {
	// Clock reads alternate start/finish: gaps between checks (the zero steps)
	// must not be charged to a check.
	steppedClock(t,
		0, 250*time.Millisecond,
		time.Hour, 90*time.Second,
		0, 1500*time.Millisecond,
	)
	var finished []DoctorCheck
	progress := func(DoctorCheckProgressEvent) func(DoctorCheck) {
		return func(c DoctorCheck) { finished = append(finished, c) }
	}
	report := runDoctorChecksWithSpecs(scriptedKubectl(), DistroKind, progress, timedSpecs("slow smoke", "quick read"))

	want := []time.Duration{250 * time.Millisecond, 90 * time.Second, 1500 * time.Millisecond}
	if len(report.Checks) != len(want) || len(finished) != len(want) {
		t.Fatalf("got %d checks and %d progress results, want %d", len(report.Checks), len(finished), len(want))
	}
	for i, d := range want {
		if report.Checks[i].Duration != d {
			t.Errorf("report check %q Duration = %v, want %v", report.Checks[i].Name, report.Checks[i].Duration, d)
		}
		if finished[i].Duration != d {
			t.Errorf("progress result %q Duration = %v, want %v", finished[i].Name, finished[i].Duration, d)
		}
	}
}

func TestDoctorCheckMessageAppendsDuration(t *testing.T) {
	tests := []struct {
		name  string
		check DoctorCheck
		want  string
	}{
		{"unmeasured check keeps the original line", DoctorCheck{Name: "dns", Detail: "ok"}, "dns — ok"},
		{"sub-second", DoctorCheck{Name: "dns", Detail: "ok", Duration: 40 * time.Millisecond}, "dns — ok (0.0s)"},
		{"seconds", DoctorCheck{Name: "smoke", Detail: "ok", Duration: 92340 * time.Millisecond}, "smoke — ok (92.3s)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := doctorCheckMessage(tc.check); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrintedRunShowsDurationsAndSlowestChecks(t *testing.T) {
	steppedClock(t,
		0, 200*time.Millisecond,
		0, 150*time.Second,
		0, 4*time.Second,
		0, 31*time.Second,
		0, 100*time.Millisecond,
	)
	out := capturePrinter(t)
	specs := timedSpecs("reconcile smoke", "curl probe", "pull smoke", "crd")
	specs[2].Run = func() DoctorCheck { return DoctorCheck{OK: false, Detail: "refused", Remedy: "fix it"} }
	report := runDoctorChecksWithSpecs(scriptedKubectl(), DistroKind, printDoctorCheckProgress, specs)
	printDoctorReportFooter(report)

	printed := out.String()
	for _, want := range []string{
		"Kubernetes nodes ready — ready (0.2s)",
		"reconcile smoke — fine (150.0s)",
		"curl probe — refused (4.0s)",
		"Remedy: fix it",
		"5 checks took 185.3s; slowest: reconcile smoke (150.0s), pull smoke (31.0s), curl probe (4.0s), Kubernetes nodes ready (0.2s), crd (0.1s)",
		"1 of 5 checks failed: curl probe",
	} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
	if strings.Index(printed, "checks took") > strings.Index(printed, "checks failed") {
		t.Errorf("timing summary must precede the failure summary:\n%s", printed)
	}
}

func TestDoctorTimingSummary(t *testing.T) {
	if got := doctorTimingSummary(DoctorReport{Checks: []DoctorCheck{{Name: "a", OK: true}}}); got != "" {
		t.Fatalf("unmeasured report must print no timing summary, got %q", got)
	}
	// Ties keep check order, and fewer checks than the limit lists them all.
	got := doctorTimingSummary(DoctorReport{Checks: []DoctorCheck{
		{Name: "first", Duration: 2 * time.Second},
		{Name: "second", Duration: 2 * time.Second},
	}})
	if want := "2 checks took 4.0s; slowest: first (2.0s), second (2.0s)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
