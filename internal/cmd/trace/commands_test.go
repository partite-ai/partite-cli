package trace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/partite-ai/partite-cli/internal/cmdutil"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func traceCommand(t *testing.T, handler func(string, map[string]any) any, args ...string) (string, error) {
	t.Helper()
	t.Setenv("PARTITE_CONFIG_DIR", t.TempDir())
	t.Setenv("PARTITE_NO_KEYRING", "1")
	t.Setenv("PARTITE_CONTEXT", "local")
	t.Setenv("PARTITE_URL", "http://mesh.test")
	t.Setenv("PARTITE_API_TOKEN", "")
	t.Setenv("PARTITE_API_KEY", "")
	t.Setenv("PARTITE_TOKEN", "")
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var q struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string]any{"data": handler(q.OperationName, q.Variables)})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), Request: r}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	var out bytes.Buffer
	app := cmdutil.NewApp()
	app.Out = &out
	app.Err = io.Discard
	app.OutputFlag = "json"
	if err := app.Init(); err != nil {
		t.Fatal(err)
	}
	cmd := New(app)
	cmd.SetArgs(args)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	err := cmd.Execute()
	return out.String(), err
}

func traceData() map[string]any {
	return map[string]any{"id": "ttrc_123", "conversationID": "rcnv_123", "createdAt": "2026-01-01T00:00:00Z", "costTotal": 1.25, "meshSnapshot": map[string]any{"id": "cmsh_1", "name": "mesh", "versionID": "cmsv_1", "versionOrdinal": 1, "agents": []any{}, "inputs": []any{}, "links": []any{}}}
}

func TestTraceGetPaginatesSummaries(t *testing.T) {
	calls := 0
	out, err := traceCommand(t, func(op string, vars map[string]any) any {
		switch op {
		case "RuntimeGetTrace":
			return map[string]any{"trace": traceData()}
		case "RuntimeTraceRequests":
			calls++
			after := vars["after"]
			if calls == 1 && after != nil {
				t.Fatalf("first cursor: %v", after)
			}
			if calls == 2 && after != "next" {
				t.Fatalf("second cursor: %v", after)
			}
			edges := make([]any, 0, 50)
			start, end := 0, 50
			if calls == 2 {
				start, end = 50, 51
			}
			for i := start; i < end; i++ {
				edges = append(edges, map[string]any{"node": map[string]any{"id": fmt.Sprintf("treq_%d", i), "conversationRequestID": fmt.Sprintf("rreq_%d", i), "index": i, "tokens": map[string]any{"input": 10, "cacheRead": 0}, "costTotal": 0.5}})
			}
			var cursor any
			if calls == 1 {
				cursor = "next"
			}
			return map[string]any{"trace": map[string]any{"requestSummaries": map[string]any{"totalCount": 51, "edges": edges, "pageInfo": map[string]any{"hasNextPage": calls == 1, "endCursor": cursor}}}}
		default:
			t.Fatalf("unexpected operation %s", op)
			return nil
		}
	}, "get", "ttrc_123")
	if err != nil {
		t.Fatal(err)
	}
	var got TraceSummary
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(got.Requests) != 51 || got.Requests[50].Index != 50 || got.Requests[0].Tokens == nil || *got.Requests[0].Tokens.Input != 10 || got.Requests[0].Tokens.CacheRead == nil || *got.Requests[0].Tokens.CacheRead != 0 {
		t.Fatalf("unexpected result: calls=%d %+v", calls, got)
	}
}

func TestTraceRequestSelectors(t *testing.T) {
	for _, tc := range []struct {
		ref, key string
		value    any
	}{{"0", "index", float64(0)}, {"treq_123", "requestID", "treq_123"}, {"rreq_123", "conversationRequestID", "rreq_123"}} {
		t.Run(tc.ref, func(t *testing.T) {
			out, err := traceCommand(t, func(op string, vars map[string]any) any {
				switch op {
				case "RuntimeGetTrace":
					return map[string]any{"trace": traceData()}
				case "RuntimeGetTraceRequest":
					if vars[tc.key] != tc.value || vars["traceID"] != "ttrc_123" {
						t.Fatalf("selectors: %#v", vars)
					}
					return map[string]any{"traceRequest": map[string]any{"id": "treq_123", "conversationRequestID": "rreq_123", "createdAt": "2026-01-01T00:00:00Z", "hops": []any{}, "tokens": map[string]any{"input": 42}}}
				default:
					t.Fatalf("unexpected operation %s", op)
					return nil
				}
			}, "request", "get", "ttrc_123", tc.ref)
			if err != nil {
				t.Fatal(err)
			}
			var got Request
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if got.ID != "treq_123" || got.TraceID != "ttrc_123" || got.Tokens == nil || *got.Tokens.Input != 42 || got.Hops == nil {
				t.Fatalf("request: %+v", got)
			}
		})
	}
}

func TestTraceRequestNotFound(t *testing.T) {
	_, err := traceCommand(t, func(op string, vars map[string]any) any {
		if op == "RuntimeGetTrace" {
			return map[string]any{"trace": traceData()}
		}
		return map[string]any{"traceRequest": nil}
	}, "request", "get", "ttrc_123", "99")
	e, ok := err.(*cmdutil.Error)
	if !ok || e.Code != cmdutil.ExitNotFound || !strings.Contains(e.Hint, "trace get") {
		t.Fatalf("error: %v", err)
	}
}

func TestTraceListUsesSummaryCount(t *testing.T) {
	out, err := traceCommand(t, func(op string, vars map[string]any) any {
		if op != "RuntimeListTraces" {
			t.Fatalf("unexpected operation %s", op)
		}
		tr := traceData()
		tr["requestSummaries"] = map[string]any{"totalCount": 75}
		return map[string]any{"traces": map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "edges": []any{map[string]any{"node": tr}}}}
	}, "list")
	if err != nil {
		t.Fatal(err)
	}
	var got []Summary
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].RequestCount != 75 || got[0].Cost == nil || *got[0].Cost != 1.25 {
		t.Fatalf("summaries: %+v", got)
	}
}

func TestTraceGetRejectsBrokenPagination(t *testing.T) {
	_, err := traceCommand(t, func(op string, vars map[string]any) any {
		if op == "RuntimeGetTrace" {
			return map[string]any{"trace": traceData()}
		}
		return map[string]any{"trace": map[string]any{"requestSummaries": map[string]any{"edges": []any{}, "pageInfo": map[string]any{"hasNextPage": true}}}}
	}, "get", "ttrc_123")
	if err == nil || !strings.Contains(err.Error(), "pagination") {
		t.Fatalf("error: %v", err)
	}
}
