package runtimeapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	observabilityMaxLogLimit   = 500
	observabilityLogWindow     = time.Hour
	observabilityMaxLogWindow  = 24 * time.Hour
	observabilityLogClockSkew  = 5 * time.Minute
	observabilityLogSizeAdvice = "request a smaller limit or a narrower time window"
)

// logQueryOptions is the bounded, resolved window of one container log read.
type logQueryOptions struct {
	start time.Time
	end   time.Time
	limit int
}

type observabilityLogEntry struct {
	Timestamp string `json:"timestamp"`
	Line      string `json:"line"`
	Container string `json:"container,omitempty"`
	Pod       string `json:"pod,omitempty"`

	nanos int64
}

type observabilityLogsResponse struct {
	Namespace    string                  `json:"namespace"`
	Server       string                  `json:"server"`
	Entries      []observabilityLogEntry `json:"entries"`
	Start        string                  `json:"start"`
	End          string                  `json:"end"`
	Limit        int                     `json:"limit"`
	Returned     int                     `json:"returned"`
	LimitReached bool                    `json:"limit_reached"`
}

// parseLogQueryOptions validates the raw query of a log request. now is sampled
// once by the caller so every bound resolves against the same instant. Requests
// outside the bounds are rejected rather than clamped; the one exception is an
// end slightly ahead of now, which absorbs client clock skew.
func parseLogQueryOptions(rawQuery string, now time.Time) (logQueryOptions, error) {
	var opts logQueryOptions
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return opts, errors.New("malformed query string")
	}
	for name, supplied := range values {
		if !slices.Contains([]string{"namespace", "server", "since", "start", "end", "limit"}, name) {
			return opts, fmt.Errorf("unknown query parameter %q", name)
		}
		if len(supplied) != 1 {
			return opts, fmt.Errorf("query parameter %q must be given once", name)
		}
	}
	if values.Has("since") && values.Has("start") {
		return opts, errors.New("since and start are mutually exclusive")
	}

	opts.limit = observabilityLogLimit
	if values.Has("limit") {
		limit, err := strconv.ParseUint(values.Get("limit"), 10, 32)
		if err != nil || limit < 1 || limit > observabilityMaxLogLimit {
			return opts, fmt.Errorf("limit must be an integer from 1 through %d", observabilityMaxLogLimit)
		}
		opts.limit = int(limit)
	}

	now = now.UTC()
	opts.end = now
	if values.Has("end") {
		end, err := parseLogTime("end", values.Get("end"))
		if err != nil {
			return opts, err
		}
		if end.After(now.Add(observabilityLogClockSkew)) {
			return opts, errors.New("end must not be more than 5m in the future")
		}
		if end.Before(now) {
			opts.end = end
		}
	}

	if values.Has("start") {
		if opts.start, err = parseLogTime("start", values.Get("start")); err != nil {
			return opts, err
		}
	} else {
		window := observabilityLogWindow
		if values.Has("since") {
			window, err = time.ParseDuration(values.Get("since"))
			if err != nil || window <= 0 || window > observabilityMaxLogWindow {
				return opts, errors.New("since must be a positive duration of at most 24h, for example 30m")
			}
		}
		opts.start = opts.end.Add(-window)
		if !representableUnixNano(opts.start) {
			return opts, errors.New("time window is outside the supported date range")
		}
	}

	if !opts.start.Before(opts.end) {
		return opts, errors.New("start must be before end")
	}
	if opts.end.Sub(opts.start) > observabilityMaxLogWindow {
		return opts, errors.New("time window must not exceed 24h")
	}
	return opts, nil
}

func parseLogTime(name, value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be an RFC3339 timestamp with a timezone", name)
	}
	if !representableUnixNano(parsed) {
		return time.Time{}, fmt.Errorf("%s is outside the supported date range", name)
	}
	return parsed.UTC(), nil
}

func representableUnixNano(t time.Time) bool {
	return !t.Before(time.Unix(0, math.MinInt64)) && !t.After(time.Unix(0, math.MaxInt64))
}

var (
	errLokiResponseInvalid  = errors.New("loki_response_invalid")
	errLokiResponseTooLarge = errors.New("loki_response_too_large")
)

// decodeLokiLogEntries reads at most the observability body cap and returns the
// newest limit entries. A partial or unexpected body is an error, never an
// empty window.
func decodeLokiLogEntries(body io.Reader, limit int) ([]observabilityLogEntry, error) {
	raw, err := io.ReadAll(io.LimitReader(body, observabilityBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > observabilityBodyLimit {
		return nil, errLokiResponseTooLarge
	}
	var payload struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string `json:"resultType"`
			Result     *[]struct {
				Stream map[string]string `json:"stream"`
				Values [][]*string       `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Status != "success" || payload.Data.Result == nil {
		return nil, errLokiResponseInvalid
	}
	if kind := payload.Data.ResultType; kind != "" && kind != "streams" {
		return nil, errLokiResponseInvalid
	}
	entries := make([]observabilityLogEntry, 0, observabilityLogLimit)
	for _, stream := range *payload.Data.Result {
		for _, value := range stream.Values {
			if len(value) < 2 || value[0] == nil || value[1] == nil {
				return nil, errLokiResponseInvalid
			}
			nanos, err := strconv.ParseUint(*value[0], 10, 63)
			if err != nil {
				return nil, errLokiResponseInvalid
			}
			entries = append(entries, observabilityLogEntry{
				Timestamp: *value[0], Line: *value[1],
				Container: stream.Stream["container"], Pod: stream.Stream["pod"],
				nanos: int64(nanos),
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.nanos != b.nanos {
			return a.nanos > b.nanos
		}
		if a.Pod != b.Pod {
			return a.Pod < b.Pod
		}
		if a.Container != b.Container {
			return a.Container < b.Container
		}
		return strings.Compare(a.Line, b.Line) < 0
	})
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}
