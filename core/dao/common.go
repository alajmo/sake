package dao

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jedib0t/go-pretty/v6/text"
	"gopkg.in/yaml.v3"

	"github.com/alajmo/sake/core"
)

// completionWithDesc is the shell completion of a name with its description,
// as cobra takes it: "<name>\t<desc>". A completion is a line, so the
// description is its first line, and a name without a description is the name
// alone.
func completionWithDesc(name string, desc string) string {
	desc, _, _ = strings.Cut(strings.TrimSpace(desc), "\n")
	desc = strings.TrimSpace(strings.ReplaceAll(desc, "\t", " "))
	if desc == "" {
		return name
	}
	return name + "\t" + desc
}

// Resource Errors

type ResourceErrors[T any] struct {
	Resource *T
	Errors   []error
}

type Resource interface {
	GetContext() string
	GetContextLine() int
}

// FormatErrors concats one or many errors attached to it for a single resource.
func FormatErrors(re Resource, errs []error) error {
	var msg = ""
	partsRe := regexp.MustCompile(`line (\d*): (.*)`)

	context := re.GetContext()

	var errPrefix = text.FgRed.Sprintf("error")
	var ptrPrefix = text.FgBlue.Sprintf("-->")
	for _, err := range errs {
		match := partsRe.FindStringSubmatch(err.Error())
		// In-case matching fails, return unformatted error
		if len(match) != 3 {
			contextLine := re.GetContextLine()

			if contextLine == -1 {
				msg = fmt.Sprintf("%s%s: %s\n  %s %s\n\n", msg, errPrefix, err, ptrPrefix, context)
			} else {
				msg = fmt.Sprintf("%s%s: %s\n  %s %s:%d\n\n", msg, errPrefix, err, ptrPrefix, context, contextLine)
			}
		} else {
			msg = fmt.Sprintf("%s%s: %s\n  %s %s:%s\n\n", msg, errPrefix, match[2], ptrPrefix, context, match[1])
		}
	}

	if msg != "" {
		return &core.ConfigErr{Msg: msg}
	}

	return nil
}

// ENV

func ParseNodeEnv(node yaml.Node) []string {
	var envs []string
	count := len(node.Content)

	for i := 0; i < count; i += 2 {
		env := fmt.Sprintf("%v=%v", node.Content[i].Value, node.Content[i+1].Value)
		envs = append(envs, env)
	}

	return envs
}

func EvaluateEnv(envList []string) ([]string, error) {
	return EvaluateEnvContext(context.Background(), envList)
}

// EvaluateEnvContext is EvaluateEnv, whose $(...) commands canceling ctx
// stops
func EvaluateEnvContext(ctx context.Context, envList []string) ([]string, error) {
	var envs []string

	for _, arg := range envList {
		kv := strings.SplitN(arg, "=", 2)

		if strings.HasPrefix(kv[1], "$(") && strings.HasSuffix(kv[1], ")") {
			kv[1] = strings.TrimPrefix(kv[1], "$(")
			kv[1] = strings.TrimSuffix(kv[1], ")")

			cmd := core.CommandContext(ctx, "bash", "-c", kv[1])
			cmd.Env = os.Environ()
			out, err := core.CombinedOutput(cmd)
			if err != nil {
				return envs, &core.ConfigEnvFailed{Name: kv[0], Err: string(out)}
			}

			envs = append(envs, fmt.Sprintf("%v=%v", kv[0], string(out)))
		} else {
			envs = append(envs, fmt.Sprintf("%v=%v", kv[0], kv[1]))
		}
	}

	return envs, nil
}

// MergeEnvs merges environment variables.
// Priority is from highest to lowest (1st env takes precedence over the last entry).
func MergeEnvs(envs ...[]string) []string {
	var mergedEnvs []string
	args := make(map[string]bool)

	for _, part := range envs {
		for _, elem := range part {
			if elem == "" {
				continue
			}

			elem = strings.TrimSuffix(elem, "\n")

			kv := strings.SplitN(elem, "=", 2)
			_, ok := args[kv[0]]

			if !ok {
				mergedEnvs = append(mergedEnvs, elem)
				args[kv[0]] = true
			}
		}
	}

	return mergedEnvs
}

// SelectFirstNonEmpty selects first non-empty string.
func SelectFirstNonEmpty(values ...string) string {
	for _, w := range values {
		if w != "" {
			return w
		}
	}

	return ""
}

func IsNullNode(node yaml.Node) bool {
	return node.Kind == 0
}

// DirYAML holds the directory keys shared by servers, tasks and task refs.
// They're decoded as nodes because YAML reads a bare `~` as null, and a bare
// `~` should mean the home directory.
type DirYAML struct {
	LocalDir  yaml.Node `yaml:"local_dir"`
	LDir      yaml.Node `yaml:"ldir"`
	RemoteDir yaml.Node `yaml:"remote_dir"`
	RDir      yaml.Node `yaml:"rdir"`
	WorkDir   yaml.Node `yaml:"work_dir"` // Removed in v0.16.0, only decoded to report an error
}

// ParseDirs returns the local and remote directory of a server, task or task
// ref named `name`, rejecting the removed `work_dir`, values that aren't
// strings and keys set together with their alias.
func (d DirYAML) ParseDirs(name string) (string, string, []error) {
	var errs []error

	if !IsNullNode(d.WorkDir) {
		errs = append(errs, &core.WorkDirRemoved{Name: name})
	}

	dir := func(key string, node yaml.Node) string {
		value, err := dirValue(name, key, node)
		if err != nil {
			errs = append(errs, err)
		}
		return value
	}

	localDir, lDir := dir("local_dir", d.LocalDir), dir("ldir", d.LDir)
	remoteDir, rDir := dir("remote_dir", d.RemoteDir), dir("rdir", d.RDir)

	// Any presence counts, so `local_dir: ""` with `ldir: /x` is also an error
	if !IsNullNode(d.LocalDir) && !IsNullNode(d.LDir) {
		errs = append(errs, &core.DirAliasMultipleDef{Name: name, Key: "local_dir", Alias: "ldir"})
	}

	if !IsNullNode(d.RemoteDir) && !IsNullNode(d.RDir) {
		errs = append(errs, &core.DirAliasMultipleDef{Name: name, Key: "remote_dir", Alias: "rdir"})
	}

	local := SelectFirstNonEmpty(localDir, lDir)

	// On Windows `D:build` is relative to the current directory of drive D:,
	// which sake can't know, so require `D:\build`
	if filepath.VolumeName(local) != "" && !filepath.IsAbs(local) {
		errs = append(errs, &core.DirDriveRelative{Name: name, Value: local, Volume: filepath.VolumeName(local)})
	}

	return local, SelectFirstNonEmpty(remoteDir, rDir), errs
}

// dirValue returns the value of the dir key `key`. A bare `~` decodes as null,
// so it's recovered from the literal value; other nulls (`null`, empty, or an
// explicit `!!null ~`) mean unset.
func dirValue(name string, key string, node yaml.Node) (string, error) {
	if IsNullNode(node) {
		return "", nil
	}

	// `rdir: *app` refers to a value defined elsewhere with `&app`
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = *node.Alias
	}

	if node.Kind != yaml.ScalarNode {
		return "", &core.DirNotString{Name: name, Key: key}
	}

	if node.ShortTag() == "!!null" {
		if node.Value == "~" && node.Style&yaml.TaggedStyle == 0 {
			return "~", nil
		}
		return "", nil
	}

	return node.Value, nil
}

// homeDir returns the user's home directory: $HOME, else the user database.
func homeDir() (string, bool) {
	if home, err := os.UserHomeDir(); err == nil {
		return home, true
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return u.HomeDir, true
	}
	return "", false
}

// expandPath expands the environment variables and a leading `~` in path, and
// joins a relative path to baseDir, the folder of the config file that set it
func expandPath(path string, baseDir string) (string, error) {
	p := os.ExpandEnv(path)

	// `~/x`, or `~\x` on Windows
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~"+string(filepath.Separator)) {
		home, ok := homeDir()
		if !ok {
			return "", fmt.Errorf("cannot expand ~ in %s: the home directory is unknown", path)
		}
		return filepath.Join(home, p[1:]), nil
	}

	if filepath.IsAbs(p) {
		return p, nil
	}

	return filepath.Join(baseDir, p), nil
}

// ResolveLocalDir returns dir as an absolute path: `~` expands to the home
// directory and a relative path is joined to baseDir, the folder of the config
// file that set it. An empty dir stays empty.
func ResolveLocalDir(dir string, baseDir string) string {
	if dir == "" {
		return ""
	}

	// `~/x`, or `~\x` on Windows
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, "~"+string(filepath.Separator)) {
		home, ok := homeDir()
		if !ok {
			// Keep the `~` so the path stays absolute and the `chdir` error
			// shows it, instead of silently using another directory
			return filepath.Join(baseDir, dir)
		}
		return filepath.Join(home, strings.TrimPrefix(dir, "~"))
	}

	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}

	// On Windows `/opt` has no drive, so it isn't absolute, but it's still
	// rooted: use the drive of the config file
	if filepath.VolumeName(dir) == "" && os.IsPathSeparator(dir[0]) {
		return filepath.Join(filepath.VolumeName(baseDir), dir)
	}

	return filepath.Join(baseDir, dir)
}

func CheckIsMappingNode(node yaml.Node) error {
	if node.Kind != 4 {
		return errors.New("expected mapping")
	}

	return nil
}

func CheckIsSequenceNode(node yaml.Node) error {
	if node.Kind != 2 {
		return errors.New("expected sequence")
	}

	return nil
}

func CheckIsScalarNode(node yaml.Node) error {
	if node.Kind != 8 {
		return errors.New("expected scalar")
	}

	return nil
}

// EvaluatePasswordContext evaluates password, if it's a $(...) command, whose
// command canceling ctx stops
func EvaluatePasswordContext(ctx context.Context, password string) (string, error) {
	if strings.HasPrefix(password, "$(") && strings.HasSuffix(password, ")") {
		password = strings.TrimPrefix(password, "$(")
		password = strings.TrimSuffix(password, ")")

		cmd := core.CommandContext(ctx, "bash", "-c", password)
		cmd.Env = os.Environ()
		out, err := core.CombinedOutput(cmd)
		if err != nil {
			return "", &core.PasswordEvalFailed{Err: string(out)}
		}

		password = strings.TrimSpace(string(out))
		return password, nil
	} else {
		return password, nil
	}
}
