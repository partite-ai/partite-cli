package mesh

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/partite-ai/partite-cli/internal/cmdutil"
	gql "github.com/partite-ai/partite-cli/internal/graphql"
	"github.com/partite-ai/partite-cli/internal/output"
	"github.com/spf13/cobra"
)

// MeshVersion is one saved state of a mesh's inputs, links and model set.
type MeshVersion struct {
	ID         string  `json:"id"`
	MeshID     string  `json:"mesh_id"`
	Ordinal    int     `json:"ordinal"`
	Label      string  `json:"label,omitempty"`
	Latest     bool    `json:"latest"`
	ModelSetID string  `json:"model_set_id"`
	CreatedAt  string  `json:"created_at"`
	UpdatedAt  string  `json:"updated_at"`
	Inputs     []Input `json:"inputs,omitempty"`
	Links      []Link  `json:"links,omitempty"`

	meshName string
}

func versionFromAPI(v gql.MeshVersionView) MeshVersion {
	return MeshVersion{
		ID:         v.Id,
		MeshID:     v.Mesh.Id,
		Ordinal:    v.Ordinal,
		Label:      cmdutil.Deref(v.Label),
		Latest:     v.Mesh.LatestVersion.Id == v.Id,
		ModelSetID: v.ModelSet.Id,
		CreatedAt:  v.CreatedAt,
		UpdatedAt:  v.UpdatedAt,
		meshName:   v.Mesh.Name,
	}
}

func versionState(v MeshVersion) string {
	if v.Latest {
		return "latest"
	}
	return ""
}

const versionHelp = `A mesh version is a saved state of a mesh: its inputs, links and model set.

Each change to a mesh's inputs, links or model set saves a new version, which
becomes the latest version. A saved version never changes. Clients pick a
version by its label or ordinal, ask for the latest version, or use a route to
split traffic between versions.

A version can be given by id (cmsv_...), by label, by ordinal number, or as
"latest".`

func listVersions(ctx context.Context, app *cmdutil.App, meshID string, opts cmdutil.ListOptions) ([]MeshVersion, error) {
	c, err := app.GQL()
	if err != nil {
		return nil, err
	}
	return cmdutil.ListAll(ctx, opts.Limit, func(ctx context.Context, first int, after *string) (cmdutil.Page[MeshVersion], error) {
		resp, err := gql.MeshVersionList(ctx, c, meshID, first, after, cmdutil.OptString(opts.Query))
		if err != nil {
			return cmdutil.Page[MeshVersion]{}, err
		}
		if resp.Mesh == nil {
			return cmdutil.Page[MeshVersion]{}, cmdutil.NotFound("mesh", meshID, "partite mesh list")
		}
		conn := resp.Mesh.Versions
		items := make([]MeshVersion, len(conn.Edges))
		for i, e := range conn.Edges {
			items[i] = versionFromAPI(e.Node)
		}
		return cmdutil.Page[MeshVersion]{Items: items, EndCursor: conn.PageInfo.EndCursor, HasNext: conn.PageInfo.HasNextPage}, nil
	})
}

func getVersion(ctx context.Context, app *cmdutil.App, id string) (MeshVersion, error) {
	c, err := app.GQL()
	if err != nil {
		return MeshVersion{}, err
	}
	resp, err := gql.MeshVersionGet(ctx, c, id)
	if err != nil {
		return MeshVersion{}, err
	}
	if resp.MeshVersion == nil {
		return MeshVersion{}, cmdutil.NotFound("mesh version", id, "partite mesh versions MESH")
	}
	v := versionFromAPI(resp.MeshVersion.MeshVersionView)
	for _, in := range resp.MeshVersion.Inputs {
		v.Inputs = append(v.Inputs, inputFromAPI(in.MeshInputView))
	}
	for _, l := range resp.MeshVersion.Links {
		v.Links = append(v.Links, linkFromAPI(l.MeshLinkView))
	}
	return v, nil
}

// ResolveVersion turns a version reference into a mesh version id. ref is a
// version id, a label, an ordinal or "latest". A label wins over an ordinal.
func ResolveVersion(ctx context.Context, app *cmdutil.App, meshID, ref string) (string, error) {
	if cmdutil.IsID(ref, "cmsv") {
		return ref, nil
	}
	if ref == "latest" {
		c, err := app.GQL()
		if err != nil {
			return "", err
		}
		resp, err := gql.GetMesh(ctx, c, meshID)
		if err != nil {
			return "", err
		}
		if resp.Mesh == nil {
			return "", cmdutil.NotFound("mesh", meshID, "partite mesh list")
		}
		return resp.Mesh.LatestVersion.Id, nil
	}
	versions, err := listVersions(ctx, app, meshID, cmdutil.ListOptions{})
	if err != nil {
		return "", err
	}
	for _, v := range versions {
		if v.Label == ref {
			return v.ID, nil
		}
	}
	if n, err := strconv.Atoi(ref); err == nil {
		for _, v := range versions {
			if v.Ordinal == n {
				return v.ID, nil
			}
		}
	}
	return "", cmdutil.NotFound("mesh version", ref, "partite mesh versions "+meshID)
}

func showVersion(app *cmdutil.App, v MeshVersion) error {
	var inputs, links []string
	for _, in := range v.Inputs {
		inputs = append(inputs, fmt.Sprintf("%s -> %s", in.Name, agentLabel(in.agentName, in.AgentID, in.agentOrdinal)))
	}
	for _, l := range v.Links {
		links = append(links, fmt.Sprintf("%s: %s -> %s", l.Name, orID(l.fromName, l.FromAgentID), orID(l.toName, l.ToAgentID)))
	}
	return app.Printer().Object(v, v.ID, []output.Field{
		{Label: "ID", Value: v.ID},
		{Label: "Mesh", Value: fmt.Sprintf("%s (%s)", v.meshName, v.MeshID)},
		{Label: "Ordinal", Value: fmt.Sprint(v.Ordinal)},
		{Label: "Label", Value: v.Label},
		{Label: "State", Value: versionState(v)},
		{Label: "Model set", Value: v.ModelSetID},
		{Label: "Inputs", Value: strings.Join(inputs, "\n")},
		{Label: "Links", Value: strings.Join(links, "\n")},
		{Label: "Created", Value: v.CreatedAt},
		{Label: "Updated", Value: v.UpdatedAt},
	})
}

func newVersionCmd(app *cmdutil.App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "List, show and delete a mesh's versions",
		Long:  versionHelp,
	}
	cmd.AddCommand(newVersionsList(app, "list"), newVersionGet(app), newVersionDelete(app))
	return cmd
}

func newVersionsList(app *cmdutil.App, use string) *cobra.Command {
	var opts cmdutil.ListOptions
	cmd := &cobra.Command{
		Use:     use + " <mesh>",
		Short:   "List a mesh's versions, newest first",
		Long:    versionHelp,
		Example: "  partite mesh versions support\n  partite mesh versions support -o json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := Meshes.Resolve(cmd.Context(), app, args[0])
			if err != nil {
				return err
			}
			items, err := listVersions(cmd.Context(), app, id, opts)
			if err != nil {
				return err
			}
			rows := make([][]string, len(items))
			for i, v := range items {
				rows[i] = []string{v.ID, fmt.Sprint(v.Ordinal), v.Label, versionState(v), cmdutil.FormatTime(v.CreatedAt)}
			}
			if items == nil {
				items = []MeshVersion{}
			}
			return app.Printer().List(items, []string{"id", "ordinal", "label", "state", "created"}, rows)
		},
	}
	if use == "list" {
		cmd.Aliases = []string{"ls"}
	}
	cmd.Flags().IntVar(&opts.Limit, "limit", 0, "most results to return (default: all)")
	cmd.Flags().StringVar(&opts.Query, "search", "", "only return versions whose label or ordinal matches this text")
	return cmd
}

// versionArgs reads either "<version-id>" or "<mesh> <version>".
func versionArgs(ctx context.Context, app *cmdutil.App, args []string) (string, error) {
	if len(args) == 1 {
		if !cmdutil.IsID(args[0], "cmsv") {
			return "", cmdutil.UsageError("give a version id (cmsv_...), or a mesh and a version label or ordinal")
		}
		return args[0], nil
	}
	meshID, err := Meshes.Resolve(ctx, app, args[0])
	if err != nil {
		return "", err
	}
	return ResolveVersion(ctx, app, meshID, args[1])
}

func newVersionGet(app *cmdutil.App) *cobra.Command {
	return &cobra.Command{
		Use:     "get <version-id> | <mesh> <version>",
		Aliases: []string{"show"},
		Short:   "Show a mesh version with its inputs and links",
		Long:    versionHelp,
		Example: "  partite mesh version get support v1\n  partite mesh version get support latest -o yaml\n  partite mesh version get cmsv_...",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := versionArgs(cmd.Context(), app, args)
			if err != nil {
				return err
			}
			v, err := getVersion(cmd.Context(), app, id)
			if err != nil {
				return err
			}
			return showVersion(app, v)
		},
	}
}

func newVersionDelete(app *cmdutil.App) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <version-id> | <mesh> <version>",
		Aliases: []string{"rm"},
		Short:   "Delete a mesh version",
		Long: `Delete a mesh version. Deleting the latest version makes the newest version
left the latest. A mesh's only version can't be deleted; delete the mesh
instead. Clients that ask for the deleted version's label stop working.`,
		Example: "  partite mesh version delete support v1\n  partite mesh version delete cmsv_... --yes",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := versionArgs(ctx, app, args)
			if err != nil {
				return err
			}
			v, err := getVersion(ctx, app, id)
			if err != nil {
				return err
			}
			what := fmt.Sprintf("version %d of mesh %s", v.Ordinal, v.meshName)
			if v.Label != "" {
				what = fmt.Sprintf("version %d (%s) of mesh %s", v.Ordinal, v.Label, v.meshName)
			}
			if err := app.Confirm(fmt.Sprintf("Delete %s?", what)); err != nil {
				return err
			}
			c, err := app.GQL()
			if err != nil {
				return err
			}
			if _, err := gql.MeshVersionDelete(ctx, c, []string{id}); err != nil {
				return err
			}
			app.Printer().Done("Deleted %s.", what)
			if app.Format() != output.Table {
				return app.Printer().Data(map[string]any{"deleted": []string{id}})
			}
			return nil
		},
	}
}

func newLabel(app *cmdutil.App) *cobra.Command {
	var version string
	cmd := &cobra.Command{
		Use:   "label <mesh> <label>",
		Short: "Give a mesh version a label",
		Long: `Give the mesh's latest version a label, or with --version another version.
Clients ask for a labelled version by its label, for example with
version_label when they start a conversation, or with a webhook's
mesh_version_label. Later changes to the mesh save new versions and don't
change what the label names.

A label names one version of a mesh at a time, so giving it to a version
moves it from the version that had it. A version has at most one label.`,
		Example: "  partite mesh label support v1\n  partite mesh label support prod --version 3",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			label := args[1]
			meshID, err := Meshes.Resolve(ctx, app, args[0])
			if err != nil {
				return err
			}
			ref := version
			if ref == "" {
				ref = "latest"
			}
			id, err := ResolveVersion(ctx, app, meshID, ref)
			if err != nil {
				return err
			}
			versions, err := listVersions(ctx, app, meshID, cmdutil.ListOptions{})
			if err != nil {
				return err
			}
			had := 0
			for _, v := range versions {
				if v.Label == label && v.ID != id {
					had = v.Ordinal
				}
			}
			c, err := app.GQL()
			if err != nil {
				return err
			}
			if _, err := gql.MeshVersionLabel(ctx, c, id, label); err != nil {
				return err
			}
			v, err := getVersion(ctx, app, id)
			if err != nil {
				return err
			}
			if had > 0 {
				app.Printer().Done("Labelled version %d of mesh %s as %s. The label moved from version %d.", v.Ordinal, v.meshName, label, had)
			} else {
				app.Printer().Done("Labelled version %d of mesh %s as %s.", v.Ordinal, v.meshName, label)
			}
			if app.Format() == output.Table {
				return nil
			}
			return showVersion(app, v)
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "version to label: a label, ordinal or id (default: the latest version)")
	return cmd
}

func newSetAgentVersion(app *cmdutil.App) *cobra.Command {
	var version string
	cmd := &cobra.Command{
		Use:   "set-agent-version <mesh> <agent>",
		Short: "Move every input and link of an agent to another of its versions",
		Long: `Save a new version of a mesh in which every input and link that uses an agent
uses one version of that agent. Without --version, the agent's latest version
is used. Use it after changing an agent, to take the change into the mesh.`,
		Example: "  partite mesh set-agent-version support triage\n  partite mesh set-agent-version support triage --version cagv_...",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			m, err := latestGraph(ctx, app, args[0])
			if err != nil {
				return err
			}
			refs := newAgentRefs(app)
			agentID, err := refs.endAgent(ctx, "agent", args[1], version)
			if err != nil {
				return err
			}
			target := version
			if target == "" {
				if target, err = refs.latestVersion(ctx, agentID); err != nil {
					return err
				}
			} else if _, _, err := refs.end(ctx, "agent", args[1], version, "", ""); err != nil {
				// The version has to be one of this agent's.
				return err
			}
			used := false
			inputs := append([]Input(nil), deref(m.Inputs)...)
			for i := range inputs {
				if inputs[i].AgentID == agentID {
					inputs[i].AgentVersionID, used = target, true
				}
			}
			links := append([]Link(nil), deref(m.Links)...)
			for i := range links {
				if links[i].FromAgentID == agentID {
					links[i].FromAgentVersionID, used = target, true
				}
				if links[i].ToAgentID == agentID {
					links[i].ToAgentVersionID, used = target, true
				}
			}
			if !used {
				return cmdutil.Errorf(cmdutil.ExitNotFound, "", "mesh %s does not use agent %s", args[0], args[1])
			}
			if sameGraph(inputs, links, deref(m.Inputs), deref(m.Links)) {
				app.Printer().Done("Mesh %s already uses version %s of agent %s.", m.Name, target, args[1])
			} else {
				ordinal, err := saveGraph(ctx, app, m.ID, inputs, links)
				if err != nil {
					return err
				}
				app.Printer().Done("Mesh %s now uses version %s of agent %s, as version %d.", m.Name, target, args[1], ordinal)
			}
			if app.Format() == output.Table {
				return nil
			}
			m, err = Meshes.Get(ctx, app, m.ID)
			if err != nil {
				return err
			}
			return Meshes.Show(app, m)
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "agent version id (default: the agent's latest version)")
	return cmd
}
