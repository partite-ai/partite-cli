package mesh

import (
	"context"
	"fmt"
	"strings"

	"github.com/partite-ai/partite-cli/internal/cmdutil"
	"github.com/partite-ai/partite-cli/internal/output"
	"github.com/spf13/cobra"
)

const linkSpecExample = `  # link.yaml
  name: ask_billing
  description: Send billing questions to the billing agent
  from_agent_id: triage            # an agent name or id
  to_agent_id: billing
  transfers_control: false
  responses:
    - name: answer
      description: The billing agent's answer
      message_type:
        type: object
        properties:
          text: {type: string, description: The reply text}`

func linkFields(l Link) []output.Field {
	var rs []string
	for _, r := range l.Responses {
		rs = append(rs, fmt.Sprintf("%s: %s", r.Name, r.Description))
	}
	return []output.Field{
		{Label: "Name", Value: l.Name},
		{Label: "Description", Value: l.Description},
		{Label: "Mesh", Value: l.MeshID},
		{Label: "From", Value: fmt.Sprintf("%s (%s, version %s)", l.fromName, l.FromAgentID, l.FromAgentVersionID)},
		{Label: "To", Value: fmt.Sprintf("%s (%s, version %s)", l.toName, l.ToAgentID, l.ToAgentVersionID)},
		{Label: "Transfers control", Value: fmt.Sprint(l.TransfersControl)},
		{Label: "Responses", Value: strings.Join(rs, "\n")},
	}
}

// findLink returns the index in links of the link with this name. fromRef,
// an agent name or id, picks between links of one name from different agents.
func findLink(ctx context.Context, refs *agentRefs, links []Link, mesh, name, fromRef string) (int, error) {
	from := ""
	if fromRef != "" {
		var err error
		if from, err = refs.agentID(ctx, fromRef); err != nil {
			return -1, err
		}
	}
	var matches []int
	for i, l := range links {
		if l.Name == name && (from == "" || l.FromAgentID == from) {
			matches = append(matches, i)
		}
	}
	switch len(matches) {
	case 0:
		return -1, cmdutil.NotFound("link", name, "partite mesh link list "+mesh)
	case 1:
		return matches[0], nil
	}
	agents := make([]string, len(matches))
	for i, at := range matches {
		agents[i] = orID(links[at].fromName, links[at].FromAgentID)
	}
	return -1, cmdutil.UsageError("mesh %s has %d links named %s, from %s; pick one with --link-from", mesh, len(matches), name, strings.Join(agents, ", "))
}

func showLink(ctx context.Context, app *cmdutil.App, mesh, name, fromRef string) error {
	m, err := latestGraph(ctx, app, mesh)
	if err != nil {
		return err
	}
	links := deref(m.Links)
	i, err := findLink(ctx, newAgentRefs(app), links, mesh, name, fromRef)
	if err != nil {
		return err
	}
	l := links[i]
	l.MeshID = m.ID
	return app.Printer().Object(l, l.Name, linkFields(l))
}

// saveLinks saves a new version of the mesh with these links in place of its
// latest version's, and the same inputs.
func saveLinks(ctx context.Context, app *cmdutil.App, refs *agentRefs, m Mesh, links []Link) (int, error) {
	inputs, links, err := refs.resolveGraph(ctx, m, deref(m.Inputs), links)
	if err != nil {
		return 0, err
	}
	return saveGraph(ctx, app, m.ID, inputs, links)
}

func newLinkCmd(app *cmdutil.App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "link",
		Aliases: []string{"links"},
		Short:   "Manage a mesh's links between agents",
		Long: `A link lets one agent of a mesh (from) send work to another (to). The from
agent sees the link as a tool named after it, with the description telling
it when to use the link.

A link that transfers control hands the conversation over: the to agent
carries on with the user. A link that does not acts like a call: the to agent
does the work and replies with one of the link's responses, each with a JSON
schema. Such a link needs at least one response.

A response's message_type is the JSON schema of an object, and each of its
properties needs a description.

A link is given by its name. When links from different agents share a
name, --link-from picks one by the agent it runs from.

Each add, update or remove saves a new version of the mesh, with the change
made to its latest version. Older versions keep their links.`,
	}
	cmd.AddCommand(newLinkList(app), newLinkGet(app), newLinkAdd(app), newLinkUpdate(app), newLinkRemove(app))
	return cmd
}

func newLinkList(app *cmdutil.App) *cobra.Command {
	return &cobra.Command{
		Use:     "list <mesh>",
		Aliases: []string{"ls"},
		Short:   "List a mesh's links",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := latestGraph(cmd.Context(), app, args[0])
			if err != nil {
				return err
			}
			links := deref(m.Links)
			rows := make([][]string, len(links))
			for i, l := range links {
				links[i].MeshID = m.ID
				rows[i] = []string{l.Name, orID(l.fromName, l.FromAgentID), orID(l.toName, l.ToAgentID), fmt.Sprint(l.TransfersControl), formatResponses(l.Responses)}
			}
			if links == nil {
				links = []Link{}
			}
			return app.Printer().List(links, []string{"name", "from", "to", "transfers", "responses"}, rows)
		},
	}
}

func newLinkGet(app *cmdutil.App) *cobra.Command {
	var linkFrom string
	cmd := &cobra.Command{
		Use:     "get <mesh> <link>",
		Aliases: []string{"show"},
		Short:   "Show one of a mesh's links",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return showLink(cmd.Context(), app, args[0], args[1], linkFrom)
		},
	}
	cmd.Flags().StringVar(&linkFrom, "link-from", "", "name or id of the agent the link runs from, when links share a name")
	return cmd
}

func newLinkAdd(app *cmdutil.App) *cobra.Command {
	var spec Link
	var file string
	cmd := &cobra.Command{
		Use:   "add <mesh> [name]",
		Short: "Add a link between two agents of a mesh",
		Long: `Add a link to a mesh, saving a new version of the mesh. Give the agents
with --from and --to, by name or id. Without --from-version or --to-version,
the link uses each agent's latest version. Responses come from -f.`,
		Example: `  partite mesh link add support ask_billing --from triage --to billing --transfers-control \
    --description "Hand billing questions to the billing agent"
  partite mesh link add support -f link.yaml

` + linkSpecExample,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			flags := spec
			f := cmd.Flags()
			if file != "" {
				if err := app.ReadSpec(file, &spec); err != nil {
					return err
				}
				if f.Changed("from") {
					spec.FromAgentID = flags.FromAgentID
				}
				if f.Changed("from-version") {
					spec.FromAgentVersionID = flags.FromAgentVersionID
				}
				if f.Changed("to") {
					spec.ToAgentID = flags.ToAgentID
				}
				if f.Changed("to-version") {
					spec.ToAgentVersionID = flags.ToAgentVersionID
				}
				if f.Changed("description") {
					spec.Description = flags.Description
				}
				if f.Changed("transfers-control") {
					spec.TransfersControl = flags.TransfersControl
				}
			}
			if len(args) == 2 {
				spec.Name = args[1]
			}
			if spec.Name == "" {
				return cmdutil.UsageError("a name is required")
			}
			m, err := latestGraph(ctx, app, args[0])
			if err != nil {
				return err
			}
			refs := newAgentRefs(app)
			ordinal, err := saveLinks(ctx, app, refs, m, append(append([]Link(nil), deref(m.Links)...), spec))
			if err != nil {
				return err
			}
			app.Printer().Done("Added link %s to mesh %s, as version %d.", spec.Name, args[0], ordinal)
			if app.Format() == output.Table {
				return nil
			}
			fromID, err := refs.endAgent(ctx, "link "+spec.Name+" (from)", spec.FromAgentID, spec.FromAgentVersionID)
			if err != nil {
				return err
			}
			return showLink(ctx, app, m.ID, spec.Name, fromID)
		},
	}
	cmd.Flags().StringVar(&spec.FromAgentID, "from", "", "name or id of the agent the link runs from")
	cmd.Flags().StringVar(&spec.FromAgentVersionID, "from-version", "", "version id of the from agent to pin")
	cmd.Flags().StringVar(&spec.ToAgentID, "to", "", "name or id of the agent the link runs to")
	cmd.Flags().StringVar(&spec.ToAgentVersionID, "to-version", "", "version id of the to agent to pin")
	cmd.Flags().StringVar(&spec.Description, "description", "", "when the from agent should use the link")
	cmd.Flags().BoolVar(&spec.TransfersControl, "transfers-control", false, "hand the conversation to the to agent")
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the link from a YAML or JSON file")
	return cmd
}

func newLinkUpdate(app *cmdutil.App) *cobra.Command {
	var name, description, from, fromVersion, to, toVersion, file, linkFrom string
	var transfers bool
	cmd := &cobra.Command{
		Use:   "update <mesh> <link>",
		Short: "Change a link's name, description, agents or responses",
		Long: `Change one of a mesh's links, saving a new version of the mesh. Only the
flags you pass change. With -f, the file's responses and transfers_control
replace the link's, and its other fields replace the link's where they are
set.

--from and --to move an end to another agent's latest version; --from-version
and --to-version pin a version.`,
		Example: `  partite mesh link update support ask_billing --description "Billing and refunds"
  partite mesh link update support ask_billing -f link.yaml`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			m, err := latestGraph(ctx, app, args[0])
			if err != nil {
				return err
			}
			refs := newAgentRefs(app)
			links := append([]Link(nil), deref(m.Links)...)
			at, err := findLink(ctx, refs, links, args[0], args[1], linkFrom)
			if err != nil {
				return err
			}
			cur := links[at]
			want := cur
			want.FromAgentVersionID, want.ToAgentVersionID = "", ""
			if file != "" {
				var spec Link
				if err := app.ReadSpec(file, &spec); err != nil {
					return err
				}
				want.Responses = spec.Responses
				want.TransfersControl = spec.TransfersControl
				if spec.Name != "" {
					want.Name = spec.Name
				}
				if spec.Description != "" {
					want.Description = spec.Description
				}
				if spec.FromAgentID != "" || spec.FromAgentVersionID != "" {
					want.FromAgentID, want.FromAgentVersionID = spec.FromAgentID, spec.FromAgentVersionID
				}
				if spec.ToAgentID != "" || spec.ToAgentVersionID != "" {
					want.ToAgentID, want.ToAgentVersionID = spec.ToAgentID, spec.ToAgentVersionID
				}
			}
			f := cmd.Flags()
			if f.Changed("name") {
				want.Name = name
			}
			if f.Changed("description") {
				want.Description = description
			}
			if f.Changed("transfers-control") {
				want.TransfersControl = transfers
			}
			if f.Changed("from") {
				want.FromAgentID, want.FromAgentVersionID = from, ""
			}
			if f.Changed("from-version") {
				want.FromAgentVersionID = fromVersion
			}
			if f.Changed("to") {
				want.ToAgentID, want.ToAgentVersionID = to, ""
			}
			if f.Changed("to-version") {
				want.ToAgentVersionID = toVersion
			}
			changedAny := false
			for _, n := range []string{"name", "description", "transfers-control", "from", "from-version", "to", "to-version"} {
				changedAny = changedAny || f.Changed(n)
			}
			if file == "" && !changedAny {
				return cmdutil.UsageError("nothing to change; pass a flag such as --description, or -f")
			}
			// An end that stays on its agent keeps its version.
			if want.FromAgentID == cur.FromAgentID && want.FromAgentVersionID == "" {
				want.FromAgentVersionID = cur.FromAgentVersionID
			}
			if want.ToAgentID == cur.ToAgentID && want.ToAgentVersionID == "" {
				want.ToAgentVersionID = cur.ToAgentVersionID
			}
			links[at] = want
			inputs, links, err := refs.resolveGraph(ctx, m, deref(m.Inputs), links)
			if err != nil {
				return err
			}
			if sameGraph(inputs, links, deref(m.Inputs), deref(m.Links)) {
				app.Printer().Done("Link %s is already up to date.", want.Name)
			} else {
				ordinal, err := saveGraph(ctx, app, m.ID, inputs, links)
				if err != nil {
					return err
				}
				app.Printer().Done("Updated link %s, as version %d of mesh %s.", want.Name, ordinal, args[0])
			}
			if app.Format() == output.Table {
				return nil
			}
			return showLink(ctx, app, m.ID, want.Name, links[at].FromAgentID)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&description, "description", "", "new description")
	cmd.Flags().BoolVar(&transfers, "transfers-control", false, "hand the conversation to the to agent")
	cmd.Flags().StringVar(&from, "from", "", "name or id of the agent the link runs from")
	cmd.Flags().StringVar(&fromVersion, "from-version", "", "version id of the from agent to pin")
	cmd.Flags().StringVar(&to, "to", "", "name or id of the agent the link runs to")
	cmd.Flags().StringVar(&toVersion, "to-version", "", "version id of the to agent to pin")
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the responses and other fields from a YAML or JSON file")
	cmd.Flags().StringVar(&linkFrom, "link-from", "", "name or id of the agent the link runs from, when links share a name")
	return cmd
}

func newLinkRemove(app *cmdutil.App) *cobra.Command {
	var linkFrom string
	cmd := &cobra.Command{
		Use:     "remove <mesh> <link>...",
		Aliases: []string{"rm", "delete"},
		Short:   "Remove links from a mesh",
		Long: `Remove links from a mesh, saving a new version of the mesh without them.
A link that starts at an agent only a removed link reached must go too, or
the save is refused.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			m, err := latestGraph(ctx, app, args[0])
			if err != nil {
				return err
			}
			refs := newAgentRefs(app)
			links := deref(m.Links)
			removed := map[int]bool{}
			for _, name := range args[1:] {
				i, err := findLink(ctx, refs, links, args[0], name, linkFrom)
				if err != nil {
					return err
				}
				removed[i] = true
			}
			if err := app.Confirm(fmt.Sprintf("Remove %s from mesh %s: %s?", cmdutil.Plural(len(removed), "link"), args[0], strings.Join(args[1:], ", "))); err != nil {
				return err
			}
			var kept []Link
			for i, l := range links {
				if !removed[i] {
					kept = append(kept, l)
				}
			}
			ordinal, err := saveLinks(ctx, app, refs, m, kept)
			if err != nil {
				return err
			}
			app.Printer().Done("Removed %s from mesh %s, as version %d.", cmdutil.Plural(len(removed), "link"), args[0], ordinal)
			if app.Format() != output.Table {
				return app.Printer().Data(map[string]any{"removed": args[1:]})
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&linkFrom, "link-from", "", "name or id of the agent the links run from, when links share a name")
	return cmd
}
