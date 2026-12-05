# Working Directory

`sake` uses two keys for the directory a command runs in:

- `remote_dir` (alias `rdir`) is used when the command runs on a remote server.
- `local_dir` (alias `ldir`) is used when the command runs on your machine.

Both can be set on servers, tasks and task-list entries. The most specific value wins, in this order:

1. task list
2. task
3. referenced task
4. server
5. default:
    - the SSH user's home directory, for remote commands
    - the folder of the `sake.yaml` that defines the task, for local commands

Values are never joined. If a task sets `remote_dir`, the server's `remote_dir` is ignored.

With nested references (a task referencing a task that references another), the task you run comes first, then each referenced task from the outermost in, with its task-list entry before the task itself. The same order applies to `shell` and `env`.

## Which key is used

| Host   | Task         | Runs on | Uses         |
|--------|--------------|---------|--------------|
| remote | remote       | server  | `remote_dir` |
| remote | local        | machine | `local_dir`  |
| local  | remote       | machine | `local_dir`  |
| local  | local        | machine | `local_dir`  |
| any    | `tty: true`  | machine | `local_dir`  |

## Remote commands (`remote_dir`)

A relative `remote_dir` starts from the SSH user's home directory, and `~` expands to it.

| Server remote_dir | Task remote_dir | Runs in           |
|-------------------|-----------------|-------------------|
| ""                | ""              | `/home/user`      |
| "app"             | ""              | `/home/user/app`  |
| "/opt/app"        | ""              | `/opt/app`        |
| ""                | "logs"          | `/home/user/logs` |
| "/opt/app"        | "logs"          | `/home/user/logs` |
| "/opt/app"        | "/var/log"      | `/var/log`        |

## Local commands (`local_dir`)

A relative `local_dir` starts from the folder of the `sake.yaml` that sets it, and `~` expands to your home directory.

| Server local_dir | Task local_dir | Runs in                  |
|------------------|----------------|--------------------------|
| ""               | ""             | `[Task Context]`         |
| "build"          | ""             | `[Server Context]/build` |
| "/tmp"           | ""             | `/tmp`                   |
| ""               | "build"        | `[Task Context]/build`   |
| "/tmp"           | "build"        | `[Task Context]/build`   |
| "build"          | "/opt"         | `/opt`                   |

`[Task Context]` and `[Server Context]` are the folders of the `sake.yaml` files where the task and the server are defined.

## Example

```yaml
servers:
  web:
    host: web.example.com
    remote_dir: /opt/app    # 4

tasks:
  work-ref:
    name: pwd
    remote_dir: /usr        # 3
    cmd: pwd

  work-dir:
    remote_dir: /home       # 2
    tasks:
      - task: work-ref

      - cmd: pwd
        name: pwd

      - cmd: pwd
        name: pwd
        rdir: /             # 1 (short alias)
```

```bash
$ sake run work-dir --output table

 Server | Pwd   | Pwd   | Pwd
--------+-------+-------+-----
 web    | /home | /home | /

# if we comment remote_dir (# 2) then we get

 Server | Pwd  | Pwd      | Pwd
--------+------+----------+-----
 web    | /usr | /opt/app | /
```

## Notes

- Use either the full name or the alias in one place, not both: `remote_dir` and `rdir` together is an error. This also applies to values merged in with a YAML merge key (`<<: *defaults`), so override a merged value with the same spelling.
- If the directory doesn't exist, the command fails and isn't run.
- Paths are used as written: environment variables like `$HOME` are not expanded, use `~` instead.
- On Windows a `local_dir` with a drive must be absolute (`D:\build`). `D:build` is relative to the current directory of drive `D:` and gives an error.
- `work_dir` was removed in v0.16.0, and using it gives an error.
