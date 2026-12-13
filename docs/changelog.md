# Changelog

## Unreleased

### Features

- `become: true` and `become_user: <user>` (default `root`) run commands on a server as another user with `sudo`, in the config, a server, a task and a command, like `become` in Ansible. A command runs as `sudo -S -p <prompt> -u <user> -H -- sh -c '<script>'`, from its `remote_dir`, with its env sent on stdin, so `sudo` doesn't log it. `become` and `become_user` are resolved separately in the order of `shell`: the command, the task, the server, then the config. It is ignored for local servers, local tasks and tty tasks, and an error to set `become: true` on one of them
- `become_password` in the config and in a server, a string or a `$(command)` like `password`, and `become_ask_pass: true` or `--become-ask-pass` (`-K`) on `sake run` and `sake exec`, give `sudo` a password for `become`. `sudo` is run with `-S` and a prompt that `sake` waits for, so the password is written to its standard input, never in a command line, and only if `sudo` asks for it. The password asked for is that of the user that connects to the server. It is asked for once, before the commands run, and a command can't read it, as the command's standard input is `/dev/null`. Without a password, `sudo` that asks for one fails with a message that says so

## 0.18.0

### Features

- An Overview button in the TUI, next to Help, shows the config files that are read (the config, the user config, the imports and the ssh config), the shell, and how many servers, tasks, tags, specs, targets, themes and env variables there are
- The panes of the TUI show how many items a filter leaves, out of how many there are: `Servers (3/10)`. They showed the number of all items

### Fixes

- Shell completion of servers, tasks, specs and targets shows the first line of their `desc`: a `desc` of more than one line made each of its lines a completion, and a server or a server group without a `desc` was completed with a trailing tab

## 0.17.0

### Features

- Support `ProxyCommand` in the ssh config for `sake run`, `sake exec` and the rest, and for `sake ssh`, like `ProxyCommand sh -c "aws ssm start-session --target %h --parameters portNumber=%p"` for AWS SSM. The tokens of `ssh_config` like `%h`, `%n`, `%p`, `%r`, `%u`, `%C` and `%%` are expanded, and the command ends with the connection. It competes with a `ProxyJump` of the ssh config as in ssh, where whichever is set first wins, and is ignored for a server with a bastion in sake
- Use the ssh-agent that `IdentityAgent` sets in the ssh config, like 1Password's, instead of only `SSH_AUTH_SOCK`. It's read as ssh reads it: the first value of the matching `Host` sections in the file's order, also from `Host *` and `Include`d files, from a `Match` block whose criteria are `all`, `host`, `originalhost`, `user` or `localuser` (others, like `exec`, are skipped), with `?` and `!` patterns, a quoted path, `~`, `${VAR}`, `$VAR`, the `%d`, `%u`, `%i`, `%L`, `%l`, `%h`, `%r`, `%p`, `%C` tokens, `SSH_AUTH_SOCK` and `none`. An unset `$VAR` means no agent, and an invalid variable name, an unset `${VAR}` or an unknown token is an error for that server
- A bastion uses the ssh-agent and `IdentityFile` of its own host in the ssh config, as ssh does for a `ProxyJump`, with the server's `identity_file` and `password` after them. A bastion whose agent can't be reached still connects with its own `IdentityFile`. A bastion with no section of its own, like a bare IP in `ProxyJump`, gets the settings of the wildcard sections that match it, like the `User` and `IdentityFile` of `Host *`

### Breaking

- A `ProxyCommand` in your ssh config now takes effect for the servers that have a `Host` section of their own, where sake ignored it, and its command has no terminal, so it can't ask for input
- An `Include` with a glob in the ssh config, like `Include config.d/*`, is now read instead of skipped, so the hosts it defines get their `HostName`, `User`, `Port`, `IdentityFile` and `ProxyJump`
- The settings of a `Match` block in the ssh config no longer join the `Host` section before it. `Match all` applies to every host, and other `Match` blocks are skipped, as sake doesn't evaluate their criteria for these settings
- `Host` patterns in the ssh config are matched as ssh matches them, so more hosts can get a section's settings: `?` is one character (`Host web?` gives `web1` its settings, where `web?` was a host of its own), a negated pattern excludes a host (`Host *.lab !bad.lab` no longer applies to `bad.lab`), and case is ignored, also for a server's own section. Patterns like `[ab]` and `{a,b}`, which ssh doesn't have, no longer match
- A bastion no longer uses the server's ssh-agent, but its own: `SSH_AUTH_SOCK`, or its host's `IdentityAgent`
- A bastion's own `IdentityFile` in the ssh config is now read, so sake can ask for its passphrase
- A `ProxyJump` hop that sets no user or port, and whose ssh config section sets none, is on port 22 and the local user's, as in ssh, instead of the server's port and user, `--user` included
- A user or port written for a bastion in `sake.yaml`, like `bob@jump:2200`, now wins over its ssh config section's, which won before
- An ssh-agent has `default_timeout` to connect and list its keys, where sake waited before. An agent that waits for the user first, like a locked agent app, can now time out: that server then connects without it

### Fixes

- Fix host names that only the system's resolver knows, like libvirt VMs, systemd-machined containers and mDNS (`.local`) hosts, being unreachable with `lookup host1vm on 127.0.0.53:53: server misbehaving`, where `ssh` and `ping` find them. sake is built without cgo, so it resolves names itself, with the DNS servers of `/etc/resolv.conf` and not the sources of `/etc/nsswitch.conf`. When it can't find a name, it now asks `getent ahosts`, where that exists (Linux and BSD), and connects to what it finds
- Fix an alias in a `ProxyJump` list, like `ProxyJump jump1,jump2`, being dialed as a host name: each hop gets its section's `HostName`, `User` and `Port`, where a user or port the hop sets wins, as in ssh. A bastion set in sake gets the `User` and `Port` it sets when its section has none, instead of the server's
- Fix `sake ssh` giving `ssh` the resolved address of a jump host, which lost the host's own ssh config section, like its `IdentityFile`: it gets the host as written, and sake's ssh config with `-F`, which may not be the one `ssh` reads
- Fix a host's own `IdentityFile` coming after the one of `Host *`, so sake used the wildcard's for a host with its own
- Fix `ProxyJump none`, which turns off a `ProxyJump` from `Host *`, being dialed as a bastion named `none`
- Fix `--user` and `--identity-file` being replaced by the `User` and `IdentityFile` of the server's ssh config section: the flags win, as `ssh -l` and `-i` do. `--identity-file` also replaces the server's `.pub` file, which matched the server's own key in the agent instead
- Fix `Key=value` and `Key = value` lines in the ssh config, which gave the value `= value`, like the user `= root`
- Fix quoted values in the ssh config keeping their quotes, like `IdentityFile "~/.ssh/my key"`, and a trailing comment joining a value, like `User root # admin`
- Fix a relative `Include` in the ssh config, like `Include config.d/work`, failing the parse, as it was opened from the current directory: it's read from `~/.ssh`, or `/etc/ssh` for a config there, as ssh does. An `Include` that can't be read or parsed is skipped, and an `Include` loop ends
- Fix a host name with a port without a dot, like `jump:2222` in `ProxyJump` or `bastion`, which was read as the host `jump:2222`, and an `ssh://` host, which was an error
- Fix an ssh-agent that never answers hanging the run: connecting to it and listing its keys take at most `default_timeout`, all the agents together, not each
- Fix "too many authentication failures" when the ssh-agent holds many keys: a server's `identity_file` key is offered first, as ssh does
- An ssh-agent that can't be reached no longer fails the whole run: a server still connects with its `identity_file` or `password`, as with ssh, and one with neither is unreachable with the agent's error. The agent is only opened when a remote server uses it

## 0.16.0

### Features

- Add `sake tui`, an interactive terminal UI for browsing servers and tasks, running tasks and executing ad-hoc commands, with live output. Use `--reload` to reload the config when it changes

### Breaking

- Replace `work_dir` with `local_dir` (alias `ldir`) and `remote_dir` (alias `rdir`), using `work_dir` now gives an error. Commands run on your machine use `local_dir`, commands run on servers use `remote_dir`, and the most specific value wins: a task's directory is no longer joined onto the server's. See [Working Directory](work-dir)
- `tty: true` tasks now run in their `local_dir`, which defaults to the folder of the config that defines the task, instead of the directory `sake` was started from
- A relative `local_dir` set in an imported config is resolved from that config's folder, instead of the folder of the config whose task references it
- Directories are used as written, environment variables like `$HOME` are no longer expanded (use `~`)
- Text output now exits non-zero when failures stop the run (`max_fail_percentage`, which is 0 by default), as table output does, also with `any_errors_fatal: false`. A run that goes on past its failures still exits 0
- A spec's `confirm: true` now asks before running the task, as `--confirm` does
- A task's own `theme` is now used by `sake run`, unless `--theme` is given
- In nested task references, a task's `local_dir`, `remote_dir`, `shell` and `env` now win over those of the tasks it references, at any depth, as they already did for a direct reference. See [Working Directory](work-dir)
- The commands of a task referenced from an imported config now default to that config's folder, instead of the folder of the config whose task references it
- Commands get an empty stdin, so a command that reads it (`read`, `cat`, a `[Y/n]` prompt) gets end-of-file instead of waiting forever
- `tty: true` tasks fail on Windows, which doesn't support them, instead of doing nothing and reporting ok
- `sake ssh` and `attach: true` fail on Windows, which doesn't support them, instead of doing nothing and reporting ok
- `default_timeout` now also limits the SSH handshake, authentication included, so a server that never answers is unreachable instead of hanging `sake run`. Authentication that waits for you, like an ssh-agent confirmation or a hardware key touch, has to finish within it too, or the connection fails once it's done; checking an unknown host key doesn't count

### Fixes

- Fail the command when its directory doesn't exist, instead of running it in another directory
- Fix directories with spaces
- Fix remote commands containing single quotes
- Show the error in text output when a local command fails to start, also with `print: stdout`
- Remove the blank line before the error in table output when a failed command printed nothing
- Fix a data race on `register` values with `strategy: free`, which could crash sake with `concurrent map writes`
- Fix garbled or lost output when a command writes to stdout and stderr at once
- Fix text output hanging with `print: stdout` or `print: stderr` when the command writes a lot to the other stream
- Fix `register` values being doubled with `print: stdout` or `print: stderr`
- Fix the `--tty` flag having no effect
- Fix environment variables in `identity_file` not being expanded
- Fix a panic on `~` in `identity_file` or `known_hosts_file` when `$HOME` is unset
- Fix inventory hosts all getting the last host's `S_HOST`, `S_USER` and `S_PORT`
- Fix inventory hosts not connecting through their server's `bastion`
- Fix hosts of a `hosts:` list or range connecting through the first host's bastion user and port, when the bastion is an SSH config alias
- Fix a local `shell` with more than one flag, like `bash -e -c`. A local `shell` is now split into words as a shell would, as a remote one already was, so quote a path with spaces: `shell: sh '/opt/my tools/wrap.sh'`
- Fix a `tty: true` task's `env` not overriding the user's environment
- Fix `sake run` hanging when reading a host key answer fails
- Fix `sake run` asking for the passphrase of a key that a local server doesn't use
- Fix a server whose bastion fails being listed as "Bastion" with the bastion's address
- Fix SSH sessions, bastion connections and the ssh-agent connection being left open
- Fix the README links to the config and command references, and `make gen-man` writing a stray `docs/command-reference.md`

## 0.15.1

### Fixes

- Fix resolving identity file in ssh config correctly when ~ is used.
- Fix public file not found when using ssh config

## 0.15.0

### Features

- Add support for multiple bastions

### Misc

- Update to go 1.20

### Fixes

- Fix issue where user/port was not set correctly when using shorthand format for host/user/port definition

## 0.14.0

### Features

- Add ability to modify prefix in text and table themes
- Hide tasks from auto-completion via spec attribute `hidden: true`
- Add print option to limit output to stdout|stderr
- Default to one of following identity files if no identity specified `~/.ssh/id_rsa`, `~/.ssh/id_ecdsa`, `~/.ssh/id_dsa`
- Add ability to modify default timeout for ssh connections

### Fixes

- [BREAKING CHANGE]: No more duplicate tasks, specs, targets, and themes
- Small fix when user config is specified but not found
- Fix some small validation issues with batch and batch-p
- A bunch of smaller fixes

## 0.13.0

### Features

- Add ability to register variables which are available to the next tasks
- Add option to ignore errors for indiviual tasks
- Add flag/spec `--list-hosts` option to list targetted hosts
- Support output options `csv`/`json`/`none`
- Add new task strategies: linear, host_pinned, free
  - `linear`: execute task for each host before proceeding to the next task (default)
  - `host_pinned`: executes tasks (serial) for a host before proceeding to the next host
  - `free`: tasks without waiting for other tasks
- Add host ordering
  - `inventory`: The order is as provided by the inventory
  - `reverse_inventory`: The order is the reverse of the inventory
  - `sorted`: Hosts are alphabetically sorted by host
  - `reverse_sorted`: Hosts are sorted by host in reverse alphabetical order
  - `random`: Hosts are randomly ordered
- Determine number of hosts to run in parallel
  - `batch`: specify number of hosts
  - `batch_p`: specify number of hosts in percentage
  - `forks`: max number of concurrent processes
- Add option to display reports at end of tasks by using `--report` flag or specifying it in `spec` definition
  - `recap`: show basic report
  - `rc`: show return code for each host and task
  - `task`: show task status for each host and task
  - `time`: show time report for each host and task
  - `all`: show all reports
- Add confirm/step task capability
  - `confirm`: for the root task
  - `step`: per task and host

### Fixes

- Fix omitting attribute `align` when creating a theme
- Abort tasks prematurely when running in parallel and AnyErrorsFatal set to true
- Fix server range (previously `[2:100]` didn't work as strings were compared)
- Fix empty error for non existing working directory and update how work_dir works

### Minor

- Add option to omit empty columns via flag `--omit-empty-columns` and spec `omit_empty_columns`
- Add option to specify target and spec via flags `--target`/`--spec`
- Add description to targets and specs
- Add server identity to environment variables
- Add silent/describe attribute to spec definition
- Add ssh user flag option

### Changes

- [**BREAKING CHANGE**]: Deprecated the parallel flag, use batch/batch_p/forks instead
- [**BREAKING CHANGE**]: Rename default environment variables from `SAKE_SERVER_*` to `S_*`, and remove task default environment variables
- [**BREAKING CHANGE**]: Shorthand flag for silent is now `Q`
- Switch to default shell when evaluating inventory
- If no command name is set on nested tasks, assign `task-$i` instead of `task`
- If `--limit` flag is higher than available hosts, then select all hosts filtered
- Update flag sorting
- Rename `--omit-empty` to `--omit-empty-rows`
- Building `sake` with go 1.19

## 0.12.1

### Fixes

- Fix port out of range when using shorthand format for hosts

## 0.12.0

### Features

- Add hosts keyword that supports having multiple hosts per server definition
  - Specify as a list
  - Specify as a string containing range (`192.168.0.[1:10:2]`)
  - Use `inventory` attribute (`kubectl get nodes`)
- Add silent flag to supress `Running...` spinner when running tasks
- Support connection string instead of 3 fields: `user@host:port`
- Support resolving IdentityFile in ssh config (`~/.ssh/config`)
- Support resolving Includes in ssh config (`~/.ssh/config`)
- Support glob pattern for Hosts (`Host *`)
- Add bastion headers to list servers
- Add flags/target config `--limit` & `--limit-p` to limit number of servers task is run on
- Add filtering servers on host regex
- Add invert flag on filtering servers
- Add flag `--all-headers` for tasks and servers
- Add sub-commands edit/list/describe [specs|targets]
- Add 3 new table outputs (table-2, table-3, table-4)
- [BREAKING CHANGE]: Simplified theme config, now it only accepts manipulation of rows and headers, not specific properties

### Fixes

- Use IdentitiesOnly if user specifies a IdentityFile
- Default to `Name`, if description is not set, in auto-completion for tasks
- Support lowercase ssh config keys (previously they had to be PascalCase)

### Deprecated

- [BREAKING CHANGE]: Removed environment variables `SAKE_IDENTITY_FILE` and `SAKE_PASSWORD`, users can use flags instead

## 0.11.0

### Fixes

- Fix not being able to parse ssh config if match keyword found [35](https://github.com/alajmo/sake/pull/35)

### Features

- Support Bastion/jump host [32](https://github.com/alajmo/sake/pull/32)

## 0.10.3

### Fixes

- Previously known_hosts didn't work correctly when specifying port other than 22
- Fix authentication failures [32](https://github.com/alajmo/sake/pull/30)

### Features

- Resolve hosts from ssh_config
- Support hashing known_host entries

## 0.10.2

### Fixes

- Allow duplicate hosts
- Fix correct exit code on remote/local task errors (#27)
- Fix local WorkDir when it's not explicitly set

## 0.10.1

### Fixes

- Small fix for WorkDir being related to calling file when server is local

## 0.10.0

### Fixes

- Fix issue where ipv6 was not added correctly to known_hosts (brackets without ip)
- Fix TTY in sub-tasks
- Only task or cmd allowed in inline `tasks` definition

### Changes

- [BREAKING CHANGE]: Updated prefix handling in text output, now supports golang templating
  - Old config:
  ```yaml
  themes:
    default:
      text:
        header: true
        header_prefix: "TASK"
        header_char: "*"
  ```

  - New config:
  ```yaml
  themes:
    default:
      text:
        header: '{{ .Style "TASK" "bold" }} {{ .Name }}'
        header_filler: "*"
  ```
- WorkDir is now relative to the calling task for local commands, previously it was to the users `cwd`
- Remove debug flag

### Features

- Add sub-command `check` to check for configuration errors
- Add `shell` property to override the default shell

## 0.1.8

### Fixes

- Support ipv6 hosts (#13)
- Fix identity_file when set via config (#7)
- Don't apply work_dir when running local tasks

## 0.1.7

### Fixes

- Use uint16 for port (#4)

## 0.1.6

This is the initial release. Basic functionality is supported: running tasks over multiple remote servers and localhost.

- Add `known_hosts_file` flag/env/config setting and `disable_verify_host` config setting
- Add `identity`/`password` pair flag/config setting
- Add sub-command ssh to easily ssh into servers
- Add `tty`/`local`/`attach` config settings
- Support nested tasks and pass down environment variables
- Add flag/config setting `ignore-unreachable` flag for ignoring unreachable servers
- Add flag/config setting `any-errors-fatal` for stopping all tasks for all servers when error is encountered
- Add `work_dir` config setting for servers and tasks
