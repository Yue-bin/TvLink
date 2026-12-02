package mcp

import (
	"encoding/json"
	"net/http"
	"time"

	"tvlink/internal/pool"
)

// usageSource returns TvLink's current in-memory usage snapshot.
type usageSource func(time.Time) pool.MonitorSnapshot

// usageSnapshot is the JSON-facing view of pool.MonitorSnapshot. Timestamps
// keep time.Time's RFC3339 encoding; zero timestamps are emitted as null.
type usageSnapshot struct {
	GeneratedAt     time.Time    `json:"generated_at"`
	GroupingEnabled bool         `json:"grouping_enabled"`
	ActiveGroup     *int         `json:"active_group"`
	Totals          usageTotals  `json:"totals"`
	Groups          []usageGroup `json:"groups"`
	Keys            []usageKey   `json:"keys"`
	Refresh         usageRefresh `json:"refresh"`
}

type usageTotals struct {
	Limit            int64   `json:"limit"`
	RealUsage        int64   `json:"real_usage"`
	EstimatedUsage   float64 `json:"estimated_usage"`
	Remaining        float64 `json:"remaining"`
	ReadyKeys        int     `json:"ready_keys"`
	TotalKeys        int     `json:"total_keys"`
	KeysWithoutUsage int     `json:"keys_without_usage"`
}

type usageGroup struct {
	Index            int     `json:"index"`
	Active           bool    `json:"active"`
	Spent            bool    `json:"spent"`
	Deferred         bool    `json:"deferred"`
	KeyCount         int     `json:"key_count"`
	ReadyKeys        int     `json:"ready_keys"`
	KeysWithoutUsage int     `json:"keys_without_usage"`
	Limit            int64   `json:"limit"`
	RealUsage        int64   `json:"real_usage"`
	EstimatedUsage   float64 `json:"estimated_usage"`
	Remaining        float64 `json:"remaining"`
	RoundUsage       float64 `json:"round_usage"`
	RoundLimit       float64 `json:"round_limit"`
}

type usageKey struct {
	Name             string     `json:"name"`
	Group            int        `json:"group"`
	UsageAvailable   bool       `json:"usage_available"`
	Limit            *int64     `json:"limit"`
	RealUsage        *int64     `json:"real_usage"`
	RealUsageAt      *time.Time `json:"real_usage_at"`
	EstimatedUsage   *float64   `json:"estimated_usage"`
	Remaining        *float64   `json:"remaining"`
	Weight           float64    `json:"weight"`
	State            string     `json:"state"`
	RetryAt          *time.Time `json:"retry_at"`
	ResearchReserved float64    `json:"research_reserved"`
	ResearchBlocked  bool       `json:"research_blocked"`
}

type usageRefresh struct {
	At          *time.Time `json:"at"`
	Size        int        `json:"size"`
	Failures    int        `json:"failures"`
	Error       *string    `json:"error"`
	RebuildAt   *time.Time `json:"rebuild_at"`
	Pending     bool       `json:"pending"`
	Requests    int        `json:"requests"`
	MaxBurst    int        `json:"max_burst"`
	RateLimited int        `json:"rate_limited"`
}

const getUsageDescription = "Get TvLink's cached Tavily usage snapshot: per-key quota, authoritative Tavily usage, in-flight estimates, remaining credits, key states, key groups, and refresh health. This tool only reads TvLink's in-memory snapshot and never calls Tavily, so it is cheap and safe to call often. Freshness is bounded by TvLink's refresh schedule; check each key's real_usage_at and the refresh block. estimated_usage is credits reserved by in-flight TvLink requests, not a forecast. research_reserved is credits reserved by in-flight research requests; research_blocked marks a key that research routing currently avoids until its remaining credits recover. weight is the current selection weight; 0 means the key is not selectable in the active group. With grouping enabled, only the active group serves requests. group is the 1-based group index (0 means ungrouped); active_group is 1-based and null when grouping is disabled or no group exists. refresh.pending means the current round has no usable group and the next request will rebuild groups, not that a refresh is in progress. Keys without a successful snapshot have usage_available=false and null quota fields; totals only include keys with usage and report keys_without_usage."

// localTools declares TvLink's own tools. officialToolsJSON stays a verbatim
// mirror of the Tavily tool schema; local tools are merged in tools().
func localTools() []map[string]any {
	return []map[string]any{
		{
			"name":        "get_usage",
			"description": getUsageDescription,
			"inputSchema": map[string]any{
				"additionalProperties": false,
				"properties":           map[string]any{},
				"type":                 "object",
			},
			"outputSchema": map[string]any{
				"additionalProperties": true,
				"type":                 "object",
			},
			"annotations": map[string]any{
				"readOnlyHint":    true,
				"destructiveHint": false,
				"idempotentHint":  true,
				"openWorldHint":   false,
			},
		},
	}
}

// writeUsage answers tools/call for get_usage without touching the Tavily proxy.
func (h *Handler) writeUsage(w http.ResponseWriter, id json.RawMessage) {
	if h.usage == nil {
		h.writeError(w, id, -32603, "usage snapshot is unavailable")
		return
	}
	now := time.Now()
	report := newUsageReport(h.usage(now), now)
	payload, err := json.Marshal(report)
	if err != nil {
		h.writeError(w, id, -32603, "encode usage snapshot")
		return
	}
	h.writeResult(w, id, map[string]any{
		"content":           []map[string]string{{"type": "text", "text": string(payload)}},
		"structuredContent": json.RawMessage(payload),
		"isError":           false,
	})
}

// newUsageReport maps a pool snapshot into the get_usage wire contract. A key
// without a successful /usage snapshot keeps its quota fields null, and the
// totals only sum keys that actually have a snapshot.
func newUsageReport(snapshot pool.MonitorSnapshot, now time.Time) usageSnapshot {
	report := usageSnapshot{
		GeneratedAt:     now,
		GroupingEnabled: snapshot.GroupingEnabled,
		Groups:          make([]usageGroup, 0, len(snapshot.Groups)),
		Keys:            make([]usageKey, 0, len(snapshot.Keys)),
		Refresh: usageRefresh{
			Size:        snapshot.Refresh.Size,
			Failures:    snapshot.Refresh.Failures,
			Pending:     snapshot.Refresh.Pending,
			Requests:    snapshot.Refresh.Requests,
			MaxBurst:    snapshot.Refresh.MaxBurst,
			RateLimited: snapshot.Refresh.RateLimited,
		},
	}
	if snapshot.GroupingEnabled && len(snapshot.Groups) > 0 {
		active := snapshot.ActiveGroup
		report.ActiveGroup = &active
	}
	if !snapshot.Refresh.At.IsZero() {
		at := snapshot.Refresh.At
		report.Refresh.At = &at
	}
	if !snapshot.Refresh.RebuildAt.IsZero() {
		rebuildAt := snapshot.Refresh.RebuildAt
		report.Refresh.RebuildAt = &rebuildAt
	}
	if snapshot.Refresh.Error != "" {
		message := snapshot.Refresh.Error
		report.Refresh.Error = &message
	}

	missingByGroup := make(map[int]int, len(snapshot.Groups))
	for _, key := range snapshot.Keys {
		item := usageKey{
			Name:             key.Name,
			Group:            key.Group,
			Weight:           key.Weight,
			State:            string(key.State),
			ResearchReserved: key.ResearchReserved,
			ResearchBlocked:  key.ResearchBlocked,
		}
		if key.RealUsageAt.IsZero() {
			report.Totals.KeysWithoutUsage++
			missingByGroup[key.Group]++
		} else {
			item.UsageAvailable = true
			limit := key.Limit
			realUsage := key.RealUsage
			estimated := key.EstimatedUsage
			remaining := key.Remaining
			realUsageAt := key.RealUsageAt
			item.Limit = &limit
			item.RealUsage = &realUsage
			item.EstimatedUsage = &estimated
			item.Remaining = &remaining
			item.RealUsageAt = &realUsageAt
			report.Totals.Limit += key.Limit
			report.Totals.RealUsage += key.RealUsage
			report.Totals.EstimatedUsage += key.EstimatedUsage
			report.Totals.Remaining += key.Remaining
		}
		if key.State == pool.StateReady {
			report.Totals.ReadyKeys++
		}
		if !key.RetryAt.IsZero() {
			retryAt := key.RetryAt
			item.RetryAt = &retryAt
		}
		report.Keys = append(report.Keys, item)
	}
	report.Totals.TotalKeys = len(snapshot.Keys)

	for _, group := range snapshot.Groups {
		report.Groups = append(report.Groups, usageGroup{
			Index:            group.Index,
			Active:           group.Active,
			Spent:            group.Spent,
			Deferred:         group.Deferred,
			KeyCount:         group.KeyCount,
			ReadyKeys:        group.ReadyKeys,
			KeysWithoutUsage: missingByGroup[group.Index],
			Limit:            group.Limit,
			RealUsage:        group.RealUsage,
			EstimatedUsage:   group.EstimatedUsage,
			Remaining:        group.Remaining,
			RoundUsage:       group.RoundUsage,
			RoundLimit:       group.RoundLimit,
		})
	}
	return report
}
