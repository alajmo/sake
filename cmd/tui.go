package cmd

import (
	"github.com/spf13/cobra"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui"
	"github.com/alajmo/sake/core/tui/views"
)

func tuiCmd(config *dao.Config, configErr *error) *cobra.Command {
	var reload bool

	cmd := cobra.Command{
		Use:   "tui",
		Short: "Open interactive TUI",
		Long: `Open an interactive terminal user interface for browsing servers, tasks, and executing commands.

Tasks run with their own spec. The options view (Ctrl-o) shows the spec of
the first selected task, and the options you change in it apply to every task
you run, as flags do with ` + "`sake run`" + `. A run takes the selected tasks and
servers that the filters show, runs the tasks in the order you selected them,
and stops at the first task that fails, as ` + "`sake run`" + ` does. Ctrl-g cancels a
run: its local commands stop, and its SSH connections close, which stops a
remote command once it notices.

Runs don't ask questions: a server with an unknown host key, or an identity
file that needs a passphrase, is unreachable. Add the key to ssh-agent, or run
a task on the server with ` + "`sake run`" + ` first. Tasks that use tty, or ask
before running (step, confirm), can't run in the TUI, and it doesn't attach to
a server after a task with attach.`,
		Example: `  # Open TUI
  sake tui

  # Open TUI with auto-reload on config changes
  sake tui --reload`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			core.CheckIfError(*configErr)

			options := tui.ConfigOptions{
				UserConfigPath: userConfigPath,
				SSHConfigPath:  sshConfigPath,
				NoColor:        noColor,
			}
			views.Version = version
			tui.RunTui(config, options, reload)
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		DisableAutoGenTag: true,
	}

	cmd.Flags().BoolVar(&reload, "reload", false, "auto-reload on config file changes")

	return &cmd
}
