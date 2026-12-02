package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"tvlink/internal/pool"
)

func TestToolsListIncludesGetUsage(t *testing.T) {
	var usage map[string]any
	for _, tool := range tools() {
		if tool["name"] == "get_usage" {
			usage = tool
			break
		}
	}
	if usage == nil {
		t.Fatal("get_usage is missing from tools/list")
	}
	schema, ok := usage["inputSchema"].(map[string]any)
	if !ok {
		t.Fatalf("inputSchema = %#v", usage["inputSchema"])
	}
	if schema["additionalProperties"] != false {
		t.Errorf("inputSchema.additionalProperties = %v, want false", schema["additionalProperties"])
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok || len(properties) != 0 {
		t.Errorf("inputSchema.properties = %#v, want empty object", schema["properties"])
	}
	output, ok := usage["outputSchema"].(map[string]any)
	if !ok || output["type"] != "object" || output["additionalProperties"] != true {
		t.Errorf("outputSchema = %#v", usage["outputSchema"])
	}
	annotations, ok := usage["annotations"].(map[string]any)
	if !ok || annotations["readOnlyHint"] != true || annotations["idempotentHint"] != true {
		t.Errorf("annotations = %#v", usage["annotations"])
	}
}

func TestGetUsageReportsCachedSnapshot(t *testing.T) {
	location := time.FixedZone("CST", 8*60*60)
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, location)
	fetchedAt := now.Add(-time.Minute)
	keys := []pool.Key{
		{Name: "primary-01", APIKey: "tvly-one"},
		{Name: "primary-02", APIKey: "tvly-two"},
	}
	p := pool.New(keys, 1)
	p.UpdateUsage("primary-01", pool.Usage{Limit: 1000, Used: 232}, fetchedAt)
	p.RecordRefreshBatch(now, 2, nil)
	handler := NewWithUsage("tlk-client", "1.2.3", http.NotFoundHandler(), p.MonitorSnapshot)

	result := getUsageResult(t, handler)
	report, text := usageReport(t, result)
	structured, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("structuredContent = %#v", result["structuredContent"])
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(text), &fromText); err != nil {
		t.Fatalf("decode content text: %v", err)
	}
	if !reflect.DeepEqual(fromText, structured) {
		t.Errorf("content text and structuredContent differ")
	}

	if report["grouping_enabled"] != false {
		t.Errorf("grouping_enabled = %#v, want false", report["grouping_enabled"])
	}
	if report["active_group"] != nil {
		t.Errorf("active_group = %#v, want null", report["active_group"])
	}
	if groups, ok := report["groups"].([]any); !ok || len(groups) != 0 {
		t.Errorf("groups = %#v, want []", report["groups"])
	}

	totals := report["totals"].(map[string]any)
	if got := jsonNumber(t, totals["limit"]); got != 1000 {
		t.Errorf("totals.limit = %v, want 1000", got)
	}
	if got := jsonNumber(t, totals["real_usage"]); got != 232 {
		t.Errorf("totals.real_usage = %v, want 232", got)
	}
	if got := jsonNumber(t, totals["estimated_usage"]); got != 0 {
		t.Errorf("totals.estimated_usage = %v, want 0", got)
	}
	if got := jsonNumber(t, totals["remaining"]); got != 768 {
		t.Errorf("totals.remaining = %v, want 768", got)
	}
	if got := jsonNumber(t, totals["ready_keys"]); got != 1 {
		t.Errorf("totals.ready_keys = %v, want 1", got)
	}
	if got := jsonNumber(t, totals["total_keys"]); got != 2 {
		t.Errorf("totals.total_keys = %v, want 2", got)
	}
	if got := jsonNumber(t, totals["keys_without_usage"]); got != 1 {
		t.Errorf("totals.keys_without_usage = %v, want 1", got)
	}

	keysPayload := report["keys"].([]any)
	if len(keysPayload) != 2 {
		t.Fatalf("keys = %d, want 2", len(keysPayload))
	}
	available := keysPayload[0].(map[string]any)
	if available["name"] != "primary-01" || available["usage_available"] != true {
		t.Errorf("first key = %#v", available)
	}
	if got := jsonNumber(t, available["limit"]); got != 1000 {
		t.Errorf("primary-01 limit = %v, want 1000", got)
	}
	if got := jsonNumber(t, available["real_usage"]); got != 232 {
		t.Errorf("primary-01 real_usage = %v, want 232", got)
	}
	if got := jsonNumber(t, available["remaining"]); got != 768 {
		t.Errorf("primary-01 remaining = %v, want 768", got)
	}
	if available["state"] != "ready" || available["retry_at"] != nil {
		t.Errorf("primary-01 state = %#v, retry_at = %#v", available["state"], available["retry_at"])
	}
	if got := parseTime(t, available["real_usage_at"]); !got.Equal(fetchedAt) {
		t.Errorf("primary-01 real_usage_at = %v, want %v", got, fetchedAt)
	}

	pending := keysPayload[1].(map[string]any)
	if pending["name"] != "primary-02" || pending["usage_available"] != false {
		t.Errorf("second key = %#v", pending)
	}
	for _, field := range []string{"limit", "real_usage", "estimated_usage", "remaining", "real_usage_at"} {
		if pending[field] != nil {
			t.Errorf("primary-02 %s = %#v, want null", field, pending[field])
		}
	}
	if pending["state"] != "pending" {
		t.Errorf("primary-02 state = %#v, want pending", pending["state"])
	}

	refresh := report["refresh"].(map[string]any)
	if got := parseTime(t, refresh["at"]); !got.Equal(now) {
		t.Errorf("refresh.at = %v, want %v", got, now)
	}
	if got := jsonNumber(t, refresh["size"]); got != 2 {
		t.Errorf("refresh.size = %v, want 2", got)
	}
	if got := jsonNumber(t, refresh["failures"]); got != 0 {
		t.Errorf("refresh.failures = %v, want 0", got)
	}
	if refresh["error"] != nil {
		t.Errorf("refresh.error = %#v, want null", refresh["error"])
	}
	if refresh["pending"] != false {
		t.Errorf("refresh.pending = %#v, want false", refresh["pending"])
	}
	if got := parseTime(t, report["generated_at"]); got.IsZero() {
		t.Error("generated_at is zero")
	}
}

func TestGetUsageEmptyPool(t *testing.T) {
	p := pool.New(nil, 1)
	handler := NewWithUsage("tlk-client", "1.2.3", http.NotFoundHandler(), p.MonitorSnapshot)

	report, _ := usageReport(t, getUsageResult(t, handler))
	for _, field := range []string{"groups", "keys"} {
		items, ok := report[field].([]any)
		if !ok || len(items) != 0 {
			t.Errorf("%s = %#v, want []", field, report[field])
		}
	}
	totals := report["totals"].(map[string]any)
	for _, field := range []string{"limit", "real_usage", "estimated_usage", "remaining", "ready_keys", "total_keys", "keys_without_usage"} {
		if got := jsonNumber(t, totals[field]); got != 0 {
			t.Errorf("totals.%s = %v, want 0", field, got)
		}
	}
}

func TestGetUsageReportsGroups(t *testing.T) {
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	keys := []pool.Key{
		{Name: "one", APIKey: "tvly-one"},
		{Name: "two", APIKey: "tvly-two"},
		{Name: "three", APIKey: "tvly-three"},
		{Name: "four", APIKey: "tvly-four"},
	}
	p := pool.New(keys, 1)
	for index, key := range keys {
		p.UpdateUsage(key.Name, pool.Usage{Limit: 100, Used: int64(10 * (index + 1))}, now)
	}
	if err := p.ConfigureGroups(pool.GroupConfig{Size: 2, UsageLimit: 10, Location: time.UTC}); err != nil {
		t.Fatalf("ConfigureGroups() error = %v", err)
	}
	if err := p.RebuildGroups(now); err != nil {
		t.Fatalf("RebuildGroups() error = %v", err)
	}
	if _, err := p.Select(now, 3); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	handler := NewWithUsage("tlk-client", "1.2.3", http.NotFoundHandler(), p.MonitorSnapshot)

	report, _ := usageReport(t, getUsageResult(t, handler))
	if report["grouping_enabled"] != true {
		t.Errorf("grouping_enabled = %#v, want true", report["grouping_enabled"])
	}
	if got := jsonNumber(t, report["active_group"]); got != 1 {
		t.Errorf("active_group = %v, want 1", got)
	}
	groups := report["groups"].([]any)
	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(groups))
	}
	var activeSeen bool
	for _, raw := range groups {
		group := raw.(map[string]any)
		if got := jsonNumber(t, group["key_count"]); got != 2 {
			t.Errorf("group %v key_count = %v, want 2", group["index"], got)
		}
		if got := jsonNumber(t, group["ready_keys"]); got != 2 {
			t.Errorf("group %v ready_keys = %v, want 2", group["index"], got)
		}
		if got := jsonNumber(t, group["round_limit"]); got != 10 {
			t.Errorf("group %v round_limit = %v, want 10", group["index"], got)
		}
		if group["active"] == true {
			activeSeen = true
			if got := jsonNumber(t, group["round_usage"]); got != 3 {
				t.Errorf("active group round_usage = %v, want 3", got)
			}
		}
	}
	if !activeSeen {
		t.Error("no active group")
	}
	totals := report["totals"].(map[string]any)
	if got := jsonNumber(t, totals["limit"]); got != 400 {
		t.Errorf("totals.limit = %v, want 400", got)
	}
	if got := jsonNumber(t, totals["real_usage"]); got != 100 {
		t.Errorf("totals.real_usage = %v, want 100", got)
	}
	if got := jsonNumber(t, totals["estimated_usage"]); got != 3 {
		t.Errorf("totals.estimated_usage = %v, want 3", got)
	}
	if got := jsonNumber(t, totals["ready_keys"]); got != 4 {
		t.Errorf("totals.ready_keys = %v, want 4", got)
	}
	for _, raw := range report["keys"].([]any) {
		key := raw.(map[string]any)
		weight := key["weight"].(float64)
		if key["group"] == float64(1) && weight <= 0 {
			t.Errorf("active group key %v weight = %v, want > 0", key["name"], weight)
		}
		if key["group"] == float64(2) && weight != 0 {
			t.Errorf("inactive group key %v weight = %v, want 0", key["name"], weight)
		}
	}
}

func TestGetUsageDoesNotCallProxy(t *testing.T) {
	var calls int
	proxy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		http.Error(w, "unexpected proxy call", http.StatusInternalServerError)
	})
	p := pool.New(nil, 1)
	handler := NewWithUsage("tlk-client", "1.2.3", proxy, p.MonitorSnapshot)

	getUsageResult(t, handler)
	if calls != 0 {
		t.Errorf("proxy calls = %d, want 0", calls)
	}
}

func TestGetUsageWithoutProvider(t *testing.T) {
	handler := New("tlk-client", "1.2.3", http.NotFoundHandler())
	payload := callGetUsage(t, handler)
	errorPayload, ok := payload["error"].(map[string]any)
	if !ok {
		t.Fatalf("error = %#v", payload["error"])
	}
	if code := int(errorPayload["code"].(float64)); code != -32603 {
		t.Errorf("error code = %d, want -32603", code)
	}
}

func TestGetUsageRequiresAuthentication(t *testing.T) {
	p := pool.New(nil, 1)
	handler := NewWithUsage("tlk-client", "1.2.3", http.NotFoundHandler(), p.MonitorSnapshot)
	request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_usage"}}`))
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func callGetUsage(t *testing.T, handler *Handler) map[string]any {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_usage","arguments":{}}}`))
	request.Header.Set("Authorization", "Bearer tlk-client")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return payload
}

func getUsageResult(t *testing.T, handler *Handler) map[string]any {
	t.Helper()
	payload := callGetUsage(t, handler)
	result, ok := payload["result"].(map[string]any)
	if !ok {
		t.Fatalf("result = %#v (body %#v)", payload["result"], payload)
	}
	if result["isError"] != false {
		t.Errorf("isError = %#v, want false", result["isError"])
	}
	return result
}

func usageReport(t *testing.T, result map[string]any) (map[string]any, string) {
	t.Helper()
	content, ok := result["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("content = %#v", result["content"])
	}
	text, ok := content[0].(map[string]any)["text"].(string)
	if !ok {
		t.Fatalf("content text = %#v", content[0])
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(text), &report); err != nil {
		t.Fatalf("decode usage report: %v", err)
	}
	return report, text
}

func parseTime(t *testing.T, value any) time.Time {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("time value = %#v, want string", value)
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatalf("parse time %q: %v", text, err)
	}
	return parsed
}

func jsonNumber(t *testing.T, value any) float64 {
	t.Helper()
	number, ok := value.(float64)
	if !ok {
		t.Fatalf("number value = %#v, want float64", value)
	}
	return number
}
