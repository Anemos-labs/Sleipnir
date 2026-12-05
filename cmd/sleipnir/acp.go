package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/anemos-labs/sleipnir/internal/acpreg"
)

// init registers the ACP agent command with the CLI dispatcher.
func init() { extraCommands["acp"] = cmdACP }

const acpUsage = `usage: sleipnir acp serve [flags]

Serves Sleipnir over the Agent Client Protocol (ACP) on stdin and stdout, so
that an editor or another coding harness can run Sleipnir agents, with the child
agents they start, as normal ACP sessions. Each turn runs as 'sleipnir run --json --delegated'.
The flags are the limits of every turn; an ACP client cannot widen them.

The client names the folder, goal, model and permission mode of a session. Its MCP servers are handed to each turn through a private config file.

commands:
  serve [flags]       be an ACP agent on stdio (docs/ACP.md)
  list [--offline]    the agents of the public ACP registry, and how each would start here
                      (installed: its program is on PATH; npx or uvx: fetched on first use);
                      allow one as a child agent with --agent-model acp:ID=WORK or agents.models
`

// cmdACP dispatches the acp subcommands.
func cmdACP(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printHelp(os.Stderr, acpUsage)
		return nil
	}
	if args[0] == "serve" {
		return cmdACPServe(ctx, args[1:])
	}
	if args[0] == "list" {
		return cmdACPList(ctx, args[1:], os.Stdout)
	}
	printHelp(os.Stderr, acpUsage)
	return errUnknownACPCommand(args[0])
}

// errUnknownACPCommand reports a subcommand the acp command does not have.
func errUnknownACPCommand(name string) error { return fmt.Errorf("acp: unknown command %q", name) }

// cmdACPList prints the public ACP registry's agents with how each would start on this machine. It looks for programs on PATH
// only; it searches nothing else.
func cmdACPList(ctx context.Context, args []string, w io.Writer) error {
	fs := newFlagSet("acp list", flag.ExitOnError)
	offline := fs.Bool("offline", false, "read only the copy of the registry kept here")
	if err := fs.Parse(args); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	agents, err := acpreg.Load(ctx, filepath.Join(stateDir(home), "cache"), *offline)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tSTARTS\tCOMMAND")
	for _, a := range agents {
		l, rerr := acpreg.Resolve(a)
		how, cmd := l.How, strings.TrimSpace(filepath.Base(l.Command)+" "+strings.Join(l.Args, " "))
		if rerr != nil {
			how, cmd = "no", rerr.Error()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.ID, a.Name, how, cmd)
	}
	return tw.Flush()
}
