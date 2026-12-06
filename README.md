<h1 align="center"><code>sake</code></h1>

<div align="center">
  <a href="https://github.com/alajmo/sake/releases">
    <img src="https://img.shields.io/github/release-pre/alajmo/sake.svg" alt="version">
  </a>

  <a href="https://github.com/alajmo/sake/actions">
    <img src="https://github.com/alajmo/sake/workflows/build/badge.svg" alt="build status">
  </a>

  <a href="https://img.shields.io/badge/license-MIT-green">
    <img src="https://img.shields.io/badge/license-MIT-green" alt="license">
  </a>

  <a href="https://golangci-lint.run/">
    <img src="https://img.shields.io/badge/linter-golangci--lint-blue" alt="golangci-lint">
  </a>

  <a href="https://pkg.go.dev/github.com/alajmo/sake">
    <img src="https://pkg.go.dev/badge/github.com/alajmo/sake.svg" alt="reference">
  </a>

  <a href="https://github.com/alajmo/sake/releases">
    <img src="https://img.shields.io/github/downloads/alajmo/sake/total.svg" alt="downloads">
  </a>
</div>

<br>

`sake` is a command runner for local and remote hosts. You define servers and tasks in `sake.yaml` file and then run the tasks on the servers.

![demo](res/output.gif)

Interested in managing your git repositories in a similar way? Check out [mani](https://github.com/alajmo/mani)!

## Features

- Auto-completion of tasks, servers and tags
- SSH into servers or docker containers `sake ssh <server>`
- List servers/tasks via `sake list servers|tasks`
- Present task output in a compact table format `sake run <task> --output table`
- Open task/server in your preferred editor `sake edit task <task>`
- Browse servers and tasks and run them from an interactive terminal UI `sake tui`
- Import other `sake.yaml` configs
- [Many more!](docs/recipes.md)

## Sponsors

Sake is an MIT-licensed open source project with ongoing development. If you'd like to support their efforts, check out:

<table>
  <tr>
    <td width="50%" align="center" valign="top">
      <a href="https://jayboard.com">
        <img src="res/sponsor-jayboard.jpg" alt="JayBoard screenshot">
      </a>
      <br>
      <a href="https://jayboard.com"><b>JayBoard</b></a> - a private visual library for saving the images, videos and pages you find anywhere on the web, organizing them with AI, and finding them again in seconds.
    </td>
    <td width="50%" align="center" valign="top">
      <a href="https://chromewebstore.google.com/detail/tabify/bokfkclamoepkmhjncgkdldmhfpgfdmo">
        <img src="res/sponsor-tabify.jpg" alt="Tabify screenshot">
      </a>
      <br>
      <a href="https://chromewebstore.google.com/detail/tabify/bokfkclamoepkmhjncgkdldmhfpgfdmo"><b>Tabify</b></a> - a Chrome extension that enhances your browsing experience with powerful window and tab management, focus-improving site blocking, and numerous features to optimize your browser workflow.
    </td>
  </tr>
</table>

## Table of Contents

- [Installation](#installation)
  - [Building From Source](#building-from-source)
- [Usage](#usage)
  - [Create a New Sake Config](#create-a-new-sake-config)
  - [Run Some Commands](#run-some-commands)
- [Documentation](#documentation)
- [License](#license)

## Installation

[![Packaging status](https://repology.org/badge/vertical-allrepos/sake.svg)](https://repology.org/project/sake/versions)

`sake` is available on Linux and Mac.

* Binaries are available on the [release](https://github.com/alajmo/sake/releases) page

* via cURL
  ```sh
  curl -sfL https://raw.githubusercontent.com/alajmo/sake/main/install.sh | sh
  ```

* via Homebrew
  ```sh
  brew tap alajmo/sake
  brew install sake
  ```

* via MacPorts
  ```sh
  sudo port install sake
  ```

* via Arch
  ```sh
  pacman -S sake
  ```

* via pkg
  ```sh
  pkg install sake
  ```

* Via Go
    ```sh
    go install github.com/alajmo/sake@latest
    ```

Auto-completion is available via `sake completion bash|zsh|fish` and man page via `sake gen`.

### Building From Source

Requires [go 1.19 or above](https://golang.org/doc/install).

1. Clone the repo
2. Build and run the executable
    ```sh
    make build && ./dist/sake

    # To build for all target platforms run (requires goreleaser CLI)
    make build-all
    ```

## Usage

### Create a New Sake Config

Run the following command:

```bash
$ sake init

Initialized sake in /tmp/sake
- Created sake.yaml

Following servers were added to sake.yaml

 Server    | Host
-----------+---------
 localhost | 0.0.0.0
```

### Run Some Commands

```bash
# List all servers
$ sake list servers

 Server    | Host
-----------+---------
 localhost | 0.0.0.0

# List all tasks
$ sake list tasks

 Task | Description
------+-------------
 ping | Pong

# Run Task
$ sake run ping --all

TASK ping: Pong ************

0.0.0.0 | pong

# Count number of files in each server in parallel
$ sake exec --all --output table --strategy=free 'find . -type f | wc -l'

 Server    | Output
-----------+--------
 localhost | 1
```

### What's Next

Check out the [examples page](/docs/examples.md) for more advanced examples and the [recipes page](/docs/recipes.md) for a list of useful recipes.

## Documentation

- [Examples](docs/examples.md)
- [Recipes](docs/recipes.md)
- [Config Reference](docs/config.md)
- [Command Reference](docs/command.md)
- Documentation
  - [Inventory](docs/inventory.md)
  - [Task Execution](docs/task-execution.md)
  - [Error Handling](docs/error-handling.md)
  - [Variables](docs/variables.md)
  - [Working Directory](docs/work-dir.md)
  - [Output](docs/output.md)
- Project
  - [Background](docs/background.md)
  - [Roadmap](docs/roadmap.md)
  - [Ansible](docs/ansible.md)
  - [Performance](docs/performance.md)
- Development
  - [Development](docs/development.md)
  - [Contributing](docs/contributing.md)
- [Changelog](docs/changelog.md)

## [License](LICENSE)

The MIT License (MIT)

Copyright (c) 2022 Samir Alajmovic
