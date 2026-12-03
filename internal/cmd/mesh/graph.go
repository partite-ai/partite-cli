package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/partite-ai/partite-cli/internal/cmdutil"
	gql "github.com/partite-ai/partite-cli/internal/graphql"
)

// Response is one reply the agent at the end of an input or link can send
// back. MessageType is a JSON schema; a string holding the schema is also
// accepted, as the terraform provider writes it.
type Response struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	MessageType json.RawMessage `json:"message_type"`
}

// Input is where a request enters a mesh: a name and the agent that takes it.
type Input struct {
	MeshID         string     `json:"mesh_id,omitempty"`
	Name           string     `json:"name"`
	AgentID        string     `json:"agent_id,omitempty"`
	AgentVersionID string     `json:"agent_version_id,omitempty"`
	Responses      []Response `json:"responses"`

	agentName    string
	agentOrdinal int
}

// Link lets one agent of a mesh send work to another. A link is known by its
// name and the agent it runs from.
type Link struct {
	MeshID             string     `json:"mesh_id,omitempty"`
	Name               string     `json:"name"`
	Description        string     `json:"description,omitempty"`
	FromAgentID        string     `json:"from_agent_id,omitempty"`
	FromAgentVersionID string     `json:"from_agent_version_id,omitempty"`
	ToAgentID          string     `json:"to_agent_id,omitempty"`
	ToAgentVersionID   string     `json:"to_agent_version_id,omitempty"`
	TransfersControl   bool       `json:"transfers_control"`
	Responses          []Response `json:"responses"`

	fromName, toName string
}

func inputFromAPI(v gql.MeshInputView) Input {
	in := Input{
		Name:           v.Name,
		AgentID:        v.AgentVersion.Agent.Id,
		AgentVersionID: v.AgentVersion.Id,
		Responses:      make([]Response, len(v.InputResponses)),
		agentName:      v.AgentVersion.Agent.Name,
		agentOrdinal:   v.AgentVersion.Ordinal,
	}
	for i, r := range v.InputResponses {
		in.Responses[i] = Response{Name: r.Name, Description: r.Description, MessageType: r.MessageType}
	}
	return in
}

func linkFromAPI(v gql.MeshLinkView) Link {
	l := Link{
		Name:               v.Name,
		Description:        cmdutil.Deref(v.Description),
		FromAgentID:        v.FromAgentVersion.Agent.Id,
		FromAgentVersionID: v.FromAgentVersion.Id,
		ToAgentID:          v.ToAgentVersion.Agent.Id,
		ToAgentVersionID:   v.ToAgentVersion.Id,
		TransfersControl:   v.TransfersControl,
		Responses:          make([]Response, len(v.LinkResponses)),
		fromName:           v.FromAgentVersion.Agent.Name,
		toName:             v.ToAgentVersion.Agent.Name,
	}
	for i, r := range v.LinkResponses {
		l.Responses[i] = Response{Name: r.Name, Description: r.Description, MessageType: r.MessageType}
	}
	return l
}

// messageTypeText returns the schema as JSON text, unwrapping a schema given
// as a string.
func messageTypeText(owner string, r Response) (string, error) {
	raw := bytes.TrimSpace(r.MessageType)
	if len(raw) == 0 || string(raw) == "null" {
		return "", cmdutil.UsageError("response %q of %s has no message_type; give a JSON schema such as {type: object}", r.Name, owner)
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	return string(raw), nil
}

func inputResponsesToAPI(owner string, rs []Response) ([]gql.NewInputResponse, error) {
	out := make([]gql.NewInputResponse, len(rs))
	for i, r := range rs {
		mt, err := messageTypeText(owner, r)
		if err != nil {
			return nil, err
		}
		out[i] = gql.NewInputResponse{Name: r.Name, Description: r.Description, MessageType: mt}
	}
	return out, nil
}

func linkResponsesToAPI(owner string, rs []Response) ([]gql.NewLinkResponse, error) {
	out := make([]gql.NewLinkResponse, len(rs))
	for i, r := range rs {
		mt, err := messageTypeText(owner, r)
		if err != nil {
			return nil, err
		}
		out[i] = gql.NewLinkResponse{Name: r.Name, Description: r.Description, MessageType: mt}
	}
	return out, nil
}

// sameResponses compares two lists of responses by name, ignoring order and
// JSON formatting.
func sameResponses(a, b []Response) bool {
	if len(a) != len(b) {
		return false
	}
	key := func(rs []Response) []Response {
		out := append([]Response(nil), rs...)
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out
	}
	a, b = key(a), key(b)
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Description != b[i].Description {
			return false
		}
		ta, errA := messageTypeText("", a[i])
		tb, errB := messageTypeText("", b[i])
		if errA != nil || errB != nil {
			return false
		}
		var va, vb any
		if json.Unmarshal([]byte(ta), &va) != nil || json.Unmarshal([]byte(tb), &vb) != nil || !reflect.DeepEqual(va, vb) {
			return false
		}
	}
	return true
}

// agentRefs resolves agent names and versions, remembering what it looked up.
type agentRefs struct {
	app          *cmdutil.App
	byName       map[string]string
	latest       map[string]string
	versionAgent map[string]string
}

func newAgentRefs(app *cmdutil.App) *agentRefs {
	return &agentRefs{app: app, byName: map[string]string{}, latest: map[string]string{}, versionAgent: map[string]string{}}
}

func (r *agentRefs) agentID(ctx context.Context, ref string) (string, error) {
	if id, ok := r.byName[ref]; ok {
		return id, nil
	}
	c, err := r.app.GQL()
	if err != nil {
		return "", err
	}
	id, err := cmdutil.Resolve(ctx, ref, "cagt", "agent", "agent", func(ctx context.Context, name string) ([]cmdutil.Named, error) {
		return cmdutil.ListAll(ctx, 0, func(ctx context.Context, first int, after *string) (cmdutil.Page[cmdutil.Named], error) {
			resp, err := gql.MeshAgentList(ctx, c, first, after, &name)
			if err != nil {
				return cmdutil.Page[cmdutil.Named]{}, err
			}
			conn := resp.Agents
			items := make([]cmdutil.Named, len(conn.Edges))
			for i, e := range conn.Edges {
				items[i] = cmdutil.Named{ID: e.Node.Id, Name: e.Node.Name}
			}
			return cmdutil.Page[cmdutil.Named]{Items: items, EndCursor: conn.PageInfo.EndCursor, HasNext: conn.PageInfo.HasNextPage}, nil
		})
	})
	if err != nil {
		return "", err
	}
	r.byName[ref] = id
	return id, nil
}

func (r *agentRefs) latestVersion(ctx context.Context, agentID string) (string, error) {
	if id, ok := r.latest[agentID]; ok {
		return id, nil
	}
	c, err := r.app.GQL()
	if err != nil {
		return "", err
	}
	resp, err := gql.MeshAgentLatestVersion(ctx, c, agentID)
	if err != nil {
		return "", err
	}
	if resp.Agent == nil {
		return "", cmdutil.NotFound("agent", agentID, "partite agent list")
	}
	r.latest[agentID] = resp.Agent.LatestVersion.Id
	return resp.Agent.LatestVersion.Id, nil
}

func (r *agentRefs) agentOfVersion(ctx context.Context, versionID string) (string, error) {
	if id, ok := r.versionAgent[versionID]; ok {
		return id, nil
	}
	if !cmdutil.IsID(versionID, "cagv") {
		return "", cmdutil.UsageError("%q is not an agent version id; they start with cagv_", versionID)
	}
	c, err := r.app.GQL()
	if err != nil {
		return "", err
	}
	resp, err := gql.GetAgentIDForVersion(ctx, c, versionID)
	if err != nil {
		return "", err
	}
	r.versionAgent[versionID] = resp.AgentVersion.Agent.Id
	return resp.AgentVersion.Agent.Id, nil
}

// end resolves one end of an input or link to an agent id and a version id.
// The agent may be a name or id, and may be left out when the version is
// given. Without a version, the end keeps keptVersion when it stays on
// keptAgent, and otherwise goes to the agent's latest version.
func (r *agentRefs) end(ctx context.Context, what, agentRef, versionID, keptAgent, keptVersion string) (string, string, error) {
	if versionID != "" {
		owner, err := r.agentOfVersion(ctx, versionID)
		if err != nil {
			return "", "", err
		}
		if agentRef != "" {
			id, err := r.agentID(ctx, agentRef)
			if err != nil {
				return "", "", err
			}
			if id != owner {
				return "", "", cmdutil.UsageError("%s: agent version %s belongs to agent %s, not %s", what, versionID, owner, agentRef)
			}
		}
		return owner, versionID, nil
	}
	if agentRef == "" {
		return "", "", cmdutil.UsageError("%s needs an agent", what)
	}
	id, err := r.agentID(ctx, agentRef)
	if err != nil {
		return "", "", err
	}
	if id == keptAgent && keptVersion != "" {
		return id, keptVersion, nil
	}
	version, err := r.latestVersion(ctx, id)
	return id, version, err
}

// resolveGraph resolves the agents of inputs and links to ids and versions.
// An input or link that cur already has, by input name or by link name and
// from agent, keeps the versions it has unless it names others or moves to
// another agent. A new one uses each agent's latest version.
func (r *agentRefs) resolveGraph(ctx context.Context, cur Mesh, inputs []Input, links []Link) ([]Input, []Link, error) {
	curInputs := map[string]Input{}
	for _, in := range deref(cur.Inputs) {
		curInputs[in.Name] = in
	}
	var outInputs []Input
	seen := map[string]bool{}
	for _, in := range inputs {
		if in.Name == "" {
			return nil, nil, cmdutil.UsageError("an input has no name")
		}
		if seen[in.Name] {
			return nil, nil, cmdutil.UsageError("two inputs are named %q", in.Name)
		}
		seen[in.Name] = true
		kept := curInputs[in.Name]
		var err error
		in.AgentID, in.AgentVersionID, err = r.end(ctx, "input "+in.Name, in.AgentID, in.AgentVersionID, kept.AgentID, kept.AgentVersionID)
		if err != nil {
			return nil, nil, err
		}
		outInputs = append(outInputs, in)
	}

	var outLinks []Link
	for _, l := range links {
		if l.Name == "" {
			return nil, nil, cmdutil.UsageError("a link has no name")
		}
		from, err := r.endAgent(ctx, "link "+l.Name+" (from)", l.FromAgentID, l.FromAgentVersionID)
		if err != nil {
			return nil, nil, err
		}
		var kept Link
		for _, c := range deref(cur.Links) {
			if c.Name == l.Name && c.FromAgentID == from {
				kept = c
				break
			}
		}
		l.FromAgentID, l.FromAgentVersionID, err = r.end(ctx, "link "+l.Name+" (from)", l.FromAgentID, l.FromAgentVersionID, kept.FromAgentID, kept.FromAgentVersionID)
		if err != nil {
			return nil, nil, err
		}
		l.ToAgentID, l.ToAgentVersionID, err = r.end(ctx, "link "+l.Name+" (to)", l.ToAgentID, l.ToAgentVersionID, kept.ToAgentID, kept.ToAgentVersionID)
		if err != nil {
			return nil, nil, err
		}
		outLinks = append(outLinks, l)
	}
	return outInputs, outLinks, nil
}

// endAgent resolves the agent of one end, from its agent or its version.
func (r *agentRefs) endAgent(ctx context.Context, what, agentRef, versionID string) (string, error) {
	if versionID != "" {
		return r.agentOfVersion(ctx, versionID)
	}
	if agentRef == "" {
		return "", cmdutil.UsageError("%s needs an agent", what)
	}
	return r.agentID(ctx, agentRef)
}

// graphSettings is the graph of resolved inputs and links, as the API takes
// it.
func graphSettings(inputs []Input, links []Link) (gql.MeshGraphSettings, error) {
	graph := gql.MeshGraphSettings{
		Inputs: make([]gql.MeshInputSettings, 0, len(inputs)),
		Links:  make([]gql.MeshLinkSettings, 0, len(links)),
	}
	for _, in := range inputs {
		responses, err := inputResponsesToAPI("input "+in.Name, in.Responses)
		if err != nil {
			return graph, err
		}
		graph.Inputs = append(graph.Inputs, gql.MeshInputSettings{Name: in.Name, AgentVersionID: in.AgentVersionID, Responses: responses})
	}
	for _, l := range links {
		responses, err := linkResponsesToAPI("link "+l.Name, l.Responses)
		if err != nil {
			return graph, err
		}
		link := gql.MeshLinkSettings{
			Name:               l.Name,
			TransfersControl:   l.TransfersControl,
			FromAgentVersionID: l.FromAgentVersionID,
			ToAgentVersionID:   l.ToAgentVersionID,
			Responses:          responses,
		}
		if l.Description != "" {
			link.Description = gql.Opt(l.Description)
		}
		graph.Links = append(graph.Links, link)
	}
	return graph, nil
}

// sameGraph reports whether two graphs of resolved inputs and links are the
// same, in any order.
func sameGraph(aInputs []Input, aLinks []Link, bInputs []Input, bLinks []Link) bool {
	if len(aInputs) != len(bInputs) || len(aLinks) != len(bLinks) {
		return false
	}
	for _, a := range aInputs {
		found := false
		for _, b := range bInputs {
			if a.Name == b.Name && a.AgentVersionID == b.AgentVersionID && sameResponses(a.Responses, b.Responses) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	matched := make([]bool, len(bLinks))
	for _, a := range aLinks {
		found := false
		for i, b := range bLinks {
			if !matched[i] && a.Name == b.Name && a.Description == b.Description && a.TransfersControl == b.TransfersControl &&
				a.FromAgentVersionID == b.FromAgentVersionID && a.ToAgentVersionID == b.ToAgentVersionID && sameResponses(a.Responses, b.Responses) {
				matched[i], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// saveGraph saves resolved inputs and links as a new version of the mesh, and
// returns the new version's ordinal.
func saveGraph(ctx context.Context, app *cmdutil.App, meshID string, inputs []Input, links []Link) (int, error) {
	graph, err := graphSettings(inputs, links)
	if err != nil {
		return 0, err
	}
	c, err := app.GQL()
	if err != nil {
		return 0, err
	}
	resp, err := gql.MeshSaveVersion(ctx, c, meshID, &gql.UpdateMesh{Graph: gql.Opt(graph)})
	if err != nil {
		return 0, err
	}
	return resp.UpdateMesh.Ordinal, nil
}

// latestGraph reads a mesh, with its latest version's inputs and links.
func latestGraph(ctx context.Context, app *cmdutil.App, ref string) (Mesh, error) {
	id, err := Meshes.Resolve(ctx, app, ref)
	if err != nil {
		return Mesh{}, err
	}
	return Meshes.Get(ctx, app, id)
}

func deref[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}

func formatResponses(rs []Response) string {
	names := make([]string, len(rs))
	for i, r := range rs {
		names[i] = r.Name
	}
	return strings.Join(names, ", ")
}

func agentLabel(name, id string, ordinal int) string {
	if name == "" {
		return id
	}
	if ordinal > 0 {
		return fmt.Sprintf("%s v%d", name, ordinal)
	}
	return name
}
