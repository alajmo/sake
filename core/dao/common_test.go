package dao

import (
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestParseEnvsYAML(t *testing.T) {
	var data = `
env:
  foo: "bar"
  hello: hello world
  script: $(echo 123)
  script: $echo 123)
`
	configYAML := ConfigYAML{}
	err := yaml.Unmarshal([]byte(data), &configYAML)
	if err != nil {
		t.Fatalf("%q", err)
	}

	envs := ParseNodeEnv(configYAML.Env)

	wanted := []string{
		"foo=bar",
		"hello=hello world",
		"script=$(echo 123)",
		"script=$echo 123)",
	}

	for i := range wanted {
		if envs[i] != wanted[i] {
			t.Fatalf(`Wanted: %q, Found: %q`, wanted[i], envs[i])
		}
	}
}

func TestEvaluateEnv(t *testing.T) {
	envs := []string{
		"foo=bar",
		"hello=hello world",
		"script=$(echo 123)",
		"script=$echo 123)",
	}

	found, err := EvaluateEnv(envs)
	if err != nil {
		t.Fatalf("%q", err)
	}

	wanted := []string{
		"foo=bar",
		"hello=hello world",
		"script=123\n",
		"script=$echo 123)",
	}

	for i := range wanted {
		if found[i] != wanted[i] {
			t.Fatalf(`Wanted: %q, Found: %q`, wanted[i], found[i])
		}
	}
}

func TestMergeEnvs(t *testing.T) {
	envsA := []string{
		"foo=bar",
		"hello=world",
	}

	envsB := []string{
		"foo=hej",
		"script=$(echo 123)",
		"xyz=zyx",
	}

	merged := MergeEnvs(envsA, envsB)

	wanted := []string{
		"foo=bar",
		"hello=world",
		"script=$(echo 123)",
		"xyz=zyx",
	}

	for i := range wanted {
		if merged[i] != wanted[i] {
			t.Fatalf(`Wanted: %q, Found: %q`, wanted[i], merged[i])
		}
	}
}

func TestSelectFirstNonEmpty(t *testing.T) {
	values := []string{
		"",
		"",
		"foo",
		"hello",
		"",
	}

	firstNonEmpty := SelectFirstNonEmpty(values...)

	if firstNonEmpty != "foo" {
		t.Fatalf(`Wanted: %q, Found: %q`, "foo", firstNonEmpty)
	}
}

// A completion is a line: "<name>\t<desc>", with the first line of the
// description, or the name alone.
func TestCompletionWithDesc(t *testing.T) {
	for _, c := range []struct {
		name, desc, want string
	}{
		{"api", "the api", "api\tthe api"},
		{"api", "", "api"},
		{"api", "  \n", "api"},
		{"api", "first line\nsecond line\n", "api\tfirst line"},
		{"api", "with\ttab", "api\twith tab"},
	} {
		if got := completionWithDesc(c.name, c.desc); got != c.want {
			t.Errorf("completionWithDesc(%q, %q) = %q, want %q", c.name, c.desc, got, c.want)
		}
	}
}

// The completions of servers and tasks have no empty or multi-line description
func TestCompletionsOfConfig(t *testing.T) {
	config := Config{
		Servers: []Server{
			{Name: "web", Group: "web", Desc: "the web\nserver"},
			{Name: "db", Group: "db"},
		},
		Tasks: []Task{
			{ID: "build", Name: "build", Desc: "compile\nit"},
			{ID: "test", Name: "test"},
			{ID: "lint", Name: "Lint code"},
		},
	}

	for _, c := range []struct {
		name string
		got  []string
		want []string
	}{
		{"servers", config.GetServerNameAndDesc(), []string{"web\tthe web", "db"}},
		{"remote servers", config.GetRemoteServerNameAndDesc(), []string{"web\tthe web", "db"}},
		{"groups", config.GetServerGroupsAndDesc(), []string{"web\tthe web", "db"}},
		{"tasks", config.GetTaskIDAndDesc(), []string{"build\tcompile", "test", "lint\tLint code"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s completions = %q, want %q", c.name, c.got, c.want)
		}
	}
}
