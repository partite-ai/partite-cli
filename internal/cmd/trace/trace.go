// Package trace shows and deletes traces: the record of what a mesh did for
// each request of a conversation.
package trace

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/partite-ai/partite-cli/internal/cmd/conversation/convapi"
	"github.com/partite-ai/partite-cli/internal/cmd/conversation/convui"
	"github.com/partite-ai/partite-cli/internal/cmdutil"
	gql "github.com/partite-ai/partite-cli/internal/graphql"
	"github.com/partite-ai/partite-cli/internal/output"
	"github.com/spf13/cobra"
)

// Mesh is the mesh version a trace ran on, as it was then.
type Mesh struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	VersionID      string `json:"version_id"`
	VersionOrdinal int    `json:"version"`
	ModelSet       string `json:"model_set,omitempty"`
}

// Summary is a trace as list prints it.
type Summary struct {
	ID             string   `json:"id"`
	ConversationID string   `json:"conversation_id"`
	CreatedAt      string   `json:"created_at"`
	Mesh           Mesh     `json:"mesh"`
	RequestCount   int      `json:"request_count"`
	Cost           *float64 `json:"cost,omitempty"`
}

type Tokens struct {
	Input      *int `json:"input,omitempty"`
	Output     *int `json:"output,omitempty"`
	Total      *int `json:"total,omitempty"`
	Uncached   *int `json:"uncached,omitempty"`
	CacheRead  *int `json:"cache_read,omitempty"`
	CacheWrite *int `json:"cache_write,omitempty"`
	Reasoning  *int `json:"reasoning,omitempty"`
}

type RequestSummary struct {
	ID         string          `json:"id"`
	RequestID  string          `json:"request_id"`
	Index      int             `json:"index"`
	CreatedAt  string          `json:"created_at"`
	Status     string          `json:"status,omitempty"`
	StatusData json.RawMessage `json:"status_data,omitempty"`
	DurationMs *float64        `json:"duration_ms,omitempty"`
	Cost       *float64        `json:"cost,omitempty"`
	Tokens     *Tokens         `json:"tokens,omitempty"`
}

type TraceSummary struct {
	ID             string           `json:"id"`
	ConversationID string           `json:"conversation_id"`
	CreatedAt      string           `json:"created_at"`
	Mesh           Mesh             `json:"mesh"`
	Cost           *float64         `json:"cost,omitempty"`
	Requests       []RequestSummary `json:"requests"`
}

func tokensFromAPI(t *gql.RuntimeTokens) *Tokens {
	if t == nil {
		return nil
	}
	return &Tokens{Input: t.Input, Output: t.Output, Total: t.Total, Uncached: t.Uncached, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite, Reasoning: t.Reasoning}
}

func status(s *gql.RequestStatus) string {
	if s == nil {
		return ""
	}
	return strings.ToLower(string(*s))
}

func summaryFromAPI(t gql.RuntimeTraceSummary) Summary {
	m := t.MeshSnapshot
	return Summary{ID: t.Id, ConversationID: t.ConversationID, CreatedAt: t.CreatedAt, Mesh: Mesh{ID: m.Id, Name: m.Name, VersionID: m.VersionID, VersionOrdinal: m.VersionOrdinal}, RequestCount: t.RequestSummaries.TotalCount, Cost: t.CostTotal}
}

func New(app *cmdutil.App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "trace",
		Aliases: []string{"traces"},
		GroupID: "runtime",
		Short:   "Show what a mesh did: requests, agents, model calls, tokens and cost",
		Long: `A trace records what a mesh did in a conversation: for each request, which
agents ran, what they were asked and said, the tools they called, and every
model call with its tokens and cost. A conversation has one trace, unless it
was started with tracing off.

A trace is named by its id (ttrc_...) or by its conversation's id (rcnv_...).`,
	}
	cmd.AddCommand(newList(app), newGet(app), newRequest(app), newView(app), newDelete(app), newUpload(app))
	return cmd
}

// parseTime reads a time for --since and --until: a duration back from now,
// such as 90m, 6h or 2d, or a date or RFC 3339 time.
func parseTime(flag, s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if strings.HasSuffix(s, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil {
			return time.Now().Add(-time.Duration(n) * 24 * time.Hour).UTC().Format(time.RFC3339), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return time.Now().Add(-d).UTC().Format(time.RFC3339), nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.UTC().Format(time.RFC3339), nil
		}
	}
	return "", cmdutil.UsageError("%s %q is not a duration (such as 6h or 2d), a date (2006-01-02) or an RFC 3339 time", flag, s)
}

func newList(app *cmdutil.App) *cobra.Command {
	var mesh, meshVersion, since, until, statusFlag, search string
	var limit int
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List traces, newest first",
		Example: `  partite trace list --mesh support --since 1d
  partite trace list --status active
  partite trace list --search "refund" --limit 10 -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := app.GQL()
			if err != nil {
				return err
			}
			var filter gql.TraceFilter
			if mesh != "" {
				id, err := convui.ResolveMeshID(ctx, app, mesh)
				if err != nil {
					return err
				}
				filter.MeshID = &id
			}
			filter.MeshVersionID = cmdutil.OptString(meshVersion)
			after, err := parseTime("--since", since)
			if err != nil {
				return err
			}
			before, err := parseTime("--until", until)
			if err != nil {
				return err
			}
			filter.CreatedAfter, filter.CreatedBefore = cmdutil.OptString(after), cmdutil.OptString(before)
			switch statusFlag {
			case "":
			case "active", "cancelled", "complete", "failed":
				s := gql.RequestStatus(strings.ToUpper(statusFlag))
				filter.Status = &s
			default:
				return cmdutil.UsageError("--status must be active, cancelled, complete or failed")
			}
			traces, err := cmdutil.ListAll(ctx, limit, func(ctx context.Context, first int, cursor *string) (cmdutil.Page[Summary], error) {
				resp, err := gql.RuntimeListTraces(ctx, c, first, cursor, cmdutil.OptString(search), &filter)
				if err != nil {
					return cmdutil.Page[Summary]{}, err
				}
				conn := resp.Traces
				items := make([]Summary, len(conn.Edges))
				for i, e := range conn.Edges {
					items[i] = summaryFromAPI(e.Node)
				}
				return cmdutil.Page[Summary]{Items: items, EndCursor: conn.PageInfo.EndCursor, HasNext: conn.PageInfo.HasNextPage}, nil
			})
			if err != nil {
				return err
			}
			if traces == nil {
				traces = []Summary{}
			}
			rows := make([][]string, len(traces))
			for i, t := range traces {
				rows[i] = []string{t.ID, t.ConversationID, t.Mesh.Name, strconv.Itoa(t.Mesh.VersionOrdinal), strconv.Itoa(t.RequestCount), cmdutil.FormatTime(t.CreatedAt)}
			}
			return app.Printer().List(traces, []string{"id", "conversation", "mesh", "version", "requests", "created"}, rows)
		},
	}
	f := cmd.Flags()
	f.StringVar(&mesh, "mesh", "", "only traces of this mesh (name or id)")
	f.StringVar(&meshVersion, "mesh-version", "", "only traces of this mesh version (id)")
	f.StringVar(&since, "since", "", "only traces created since then: a duration such as 6h or 2d, or a time")
	f.StringVar(&until, "until", "", "only traces created before then: a duration such as 6h or 2d, or a time")
	f.StringVar(&statusFlag, "status", "", "only traces with a request in this status: active, cancelled, complete or failed")
	f.StringVar(&search, "search", "", "only traces matching this text")
	f.IntVar(&limit, "limit", 50, "most traces to list; 0 for all")
	_ = cmd.RegisterFlagCompletionFunc("status", cobra.FixedCompletions([]string{"active", "cancelled", "complete", "failed"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// traceSelectors accepts a trace id, conversation id, or external conversation id.
func traceSelectors(ctx context.Context, app *cmdutil.App, ref string) (*string, *string, error) {
	var id, conv *string
	switch {
	case cmdutil.IsID(ref, "ttrc"):
		id = &ref
	case cmdutil.IsID(ref, "rcnv"):
		conv = &ref
	default:
		rest, err := app.REST()
		if err != nil {
			return nil, nil, err
		}
		convID, err := convui.ResolveConversation(ctx, &convapi.Client{REST: rest}, ref)
		if err != nil {
			return nil, nil, &cmdutil.Error{Code: cmdutil.ExitNotFound, Msg: fmt.Sprintf("trace %q not found", ref), Hint: "Name a trace by its id (ttrc_...) or its conversation's id (rcnv_...). List them with: partite trace list"}
		}
		conv = &convID
	}
	return id, conv, nil
}

func resolveTrace(ctx context.Context, app *cmdutil.App, ref string) (string, error) {
	id, conv, err := traceSelectors(ctx, app, ref)
	if err != nil {
		return "", err
	}
	c, err := app.GQL()
	if err != nil {
		return "", err
	}
	resp, err := gql.RuntimeResolveTrace(ctx, c, id, conv)
	if err != nil {
		e := app.Classify(err)
		if e.Code == cmdutil.ExitNotFound {
			e.Msg = fmt.Sprintf("trace %q not found", ref)
			e.Hint = "A conversation started with tracing off has no trace. List traces with: partite trace list"
		}
		return "", e
	}
	return resp.Trace.Id, nil
}

func fetch(ctx context.Context, app *cmdutil.App, ref string) (gql.RuntimeTraceDetail, error) {
	id, conv, err := traceSelectors(ctx, app, ref)
	if err != nil {
		return gql.RuntimeTraceDetail{}, err
	}
	c, err := app.GQL()
	if err != nil {
		return gql.RuntimeTraceDetail{}, err
	}
	resp, err := gql.RuntimeGetTrace(ctx, c, id, conv)
	if err != nil {
		return gql.RuntimeTraceDetail{}, app.Classify(err)
	}
	return resp.Trace, nil
}

func newGet(app *cmdutil.App) *cobra.Command {
	return &cobra.Command{
		Use: "get <trace|conversation>", Aliases: []string{"show"}, Short: "Show a trace and its request summaries",
		Long:    "Show each request's status, duration, tokens and cost. To see the agents, messages and model calls for one request, use partite trace request get.",
		Example: "  partite trace get rcnv_8Xk2\n  partite trace get ttrc_4Hn1 -o json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			t, err := fetch(ctx, app, args[0])
			if err != nil {
				return err
			}
			c, err := app.GQL()
			if err != nil {
				return err
			}
			requests, err := cmdutil.ListAll(ctx, 0, func(ctx context.Context, _ int, after *string) (cmdutil.Page[RequestSummary], error) {
				resp, err := gql.RuntimeTraceRequests(ctx, c, t.Id, after)
				if err != nil {
					return cmdutil.Page[RequestSummary]{}, app.Classify(err)
				}
				conn := resp.Trace.RequestSummaries
				items := make([]RequestSummary, len(conn.Edges))
				for i, edge := range conn.Edges {
					r := edge.Node
					items[i] = RequestSummary{ID: r.Id, RequestID: r.ConversationRequestID, Index: r.Index, CreatedAt: r.CreatedAt, Status: status(r.Status), StatusData: jsonOrNil(r.StatusData), DurationMs: r.DurationMs, Cost: r.CostTotal, Tokens: tokensFromAPI(r.Tokens)}
				}
				if conn.PageInfo.HasNextPage && (conn.PageInfo.EndCursor == nil || len(items) == 0 || (after != nil && *after == *conn.PageInfo.EndCursor)) {
					return cmdutil.Page[RequestSummary]{}, fmt.Errorf("invalid trace request pagination")
				}
				return cmdutil.Page[RequestSummary]{Items: items, EndCursor: conn.PageInfo.EndCursor, HasNext: conn.PageInfo.HasNextPage}, nil
			})
			if err != nil {
				return err
			}
			if requests == nil {
				requests = []RequestSummary{}
			}
			m := t.MeshSnapshot
			v := TraceSummary{ID: t.Id, ConversationID: t.ConversationID, CreatedAt: t.CreatedAt, Mesh: Mesh{ID: m.Id, Name: m.Name, VersionID: m.VersionID, VersionOrdinal: m.VersionOrdinal, ModelSet: cmdutil.Deref(m.ModelSetName)}, Cost: t.CostTotal, Requests: requests}
			if app.Format() != output.Table {
				return app.Printer().Object(v, v.ID, nil)
			}
			fields := []output.Field{{Label: "Trace", Value: v.ID}, {Label: "Conversation", Value: v.ConversationID}, {Label: "Mesh", Value: fmt.Sprintf("%s, version %d (%s)", v.Mesh.Name, v.Mesh.VersionOrdinal, v.Mesh.ID)}, {Label: "Created", Value: cmdutil.FormatTime(v.CreatedAt)}}
			if v.Cost != nil {
				fields = append(fields, output.Field{Label: "Cost", Value: fmt.Sprintf("$%.4f", *v.Cost)})
			}
			if err := app.Printer().Object(v, v.ID, fields); err != nil {
				return err
			}
			fmt.Fprintln(app.Out)
			rows := make([][]string, len(requests))
			for i, r := range requests {
				duration, cost, in, out := "", "", "", ""
				if r.DurationMs != nil {
					duration = time.Duration(*r.DurationMs * float64(time.Millisecond)).Round(time.Millisecond).String()
				}
				if r.Cost != nil {
					cost = fmt.Sprintf("$%.4f", *r.Cost)
				}
				if r.Tokens != nil {
					if r.Tokens.Input != nil {
						in = thousands(*r.Tokens.Input)
					}
					if r.Tokens.Output != nil {
						out = thousands(*r.Tokens.Output)
					}
				}
				rows[i] = []string{r.ID, strconv.Itoa(r.Index), r.RequestID, r.Status, duration, in, out, cost, cmdutil.FormatTime(r.CreatedAt)}
			}
			return app.Printer().List(requests, []string{"id", "index", "request", "status", "duration", "tokens in", "tokens out", "cost", "created"}, rows)
		},
	}
}

func newRequest(app *cmdutil.App) *cobra.Command {
	cmd := &cobra.Command{Use: "request", Short: "Inspect a request in a trace"}
	var full bool
	get := &cobra.Command{
		Use: "get <trace|conversation> <index|request-id>", Aliases: []string{"show"}, Short: "Show one request as a tree of agents and model calls",
		Long:    "Show the agents, messages, tool calls and model calls for a request. Select it by the zero-based index from trace get, its trace request id, or its conversation request id. Long text is cut to one line; --full shows all of it, including prompts.",
		Example: "  partite trace request get rcnv_8Xk2 0\n  partite trace request get ttrc_4Hn1 treq_8Xk2 --full",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			t, err := fetch(ctx, app, args[0])
			if err != nil {
				return err
			}
			var index *int
			var reqID, convID *string
			if n, err := strconv.Atoi(args[1]); err == nil {
				if n < 0 {
					return cmdutil.UsageError("request index must be zero or greater")
				}
				index = &n
			} else if cmdutil.IsID(args[1], "treq") {
				reqID = &args[1]
			} else {
				convID = &args[1]
			}
			c, err := app.GQL()
			if err != nil {
				return err
			}
			resp, err := gql.RuntimeGetTraceRequest(ctx, c, t.Id, index, reqID, convID)
			if err != nil {
				return app.Classify(err)
			}
			if resp.TraceRequest == nil {
				return cmdutil.NotFound("trace request", args[1], "partite trace get "+t.Id)
			}
			v := fromAPI(t, *resp.TraceRequest)
			if app.Format() == output.Table {
				writeTree(app.Out, convui.NewStyle(app.Out), v, full)
				return nil
			}
			return app.Printer().Object(v.Requests[0], v.Requests[0].ID, nil)
		},
	}
	get.Flags().BoolVar(&full, "full", false, "show long text and prompts in full")
	cmd.AddCommand(get)
	return cmd
}

func newView(app *cmdutil.App) *cobra.Command {
	return &cobra.Command{
		Use:   "view [trace|conversation]",
		Short: "Open a trace in the Partite web app",
		Long: `Open a trace in the Partite web app, or the list of traces when none is
given. It prints the page's URL too. The context must have a web app, which
the cloud context has.`,
		Example: `  partite trace view
  partite trace view rcnv_8Xk2`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return app.OpenWeb("observability/traces")
			}
			id := args[0]
			if !cmdutil.IsID(id, "ttrc") {
				traceID, err := resolveTrace(cmd.Context(), app, id)
				if err != nil {
					return err
				}
				id = traceID
			}
			return app.OpenRecord("trace", "observability/traces/%s", id)
		},
	}
}

func newDelete(app *cmdutil.App) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <trace|conversation>...",
		Aliases: []string{"rm"},
		Short:   "Delete traces",
		Example: "  partite trace delete ttrc_4Hn1\n  partite trace delete rcnv_8Xk2 rcnv_2Lm4 --yes",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			ids := make([]string, len(args))
			for i, ref := range args {
				if cmdutil.IsID(ref, "ttrc") {
					ids[i] = ref
					continue
				}
				id, err := resolveTrace(ctx, app, ref)
				if err != nil {
					return err
				}
				ids[i] = id
			}
			what := "trace " + strings.Join(args, ", ")
			if len(args) > 1 {
				what = cmdutil.Plural(len(args), "trace") + ": " + strings.Join(args, ", ")
			}
			if err := app.Confirm(fmt.Sprintf("Delete %s?", what)); err != nil {
				return err
			}
			c, err := app.GQL()
			if err != nil {
				return err
			}
			resp, err := gql.RuntimeDeleteTraces(ctx, c, ids)
			if err != nil {
				return err
			}
			app.Printer().Done("Deleted %s.", what)
			if app.Format() != output.Table {
				deleted := resp.DeleteTraces.Ids
				if deleted == nil {
					deleted = []string{}
				}
				return app.Printer().Data(map[string]any{"deleted": deleted})
			}
			return nil
		},
	}
}

// jsonOrNil drops JSON nulls, so that omitempty leaves them out.
func jsonOrNil(raw *json.RawMessage) json.RawMessage {
	if raw == nil || string(*raw) == "null" {
		return nil
	}
	return *raw
}
