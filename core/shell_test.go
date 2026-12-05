package core

import (
	"slices"
	"testing"
)

func TestSplitShell(t *testing.T) {
	tests := []struct {
		shell string
		want  []string
	}{
		{"bash", []string{"bash"}},
		{"bash -c", []string{"bash", "-c"}},
		{"  bash   -e\t-c  ", []string{"bash", "-e", "-c"}},
		{"sh '/opt/my tools/wrap.sh'", []string{"sh", "/opt/my tools/wrap.sh"}},
		{`sh "/opt/my tools/wrap.sh"`, []string{"sh", "/opt/my tools/wrap.sh"}},
		{`sh /opt/my\ tools/wrap.sh`, []string{"sh", "/opt/my tools/wrap.sh"}},
		{`sh "a \"b\" \$c \x"`, []string{"sh", `a "b" $c \x`}},
		{`sh 'it'\''s'`, []string{"sh", "it's"}},
		{`sh ''`, []string{"sh", ""}},
		{`sh a"b c"d`, []string{"sh", "ab cd"}},
		{"bash \\\n  -e \\\n  -c", []string{"bash", "-e", "-c"}},
		{"sh /opt/wr\\\nap.sh", []string{"sh", "/opt/wrap.sh"}},
		{"sh \"/opt/my \\\ntools\"", []string{"sh", "/opt/my tools"}},
		{"sh '/opt/a\\\nb'", []string{"sh", "/opt/a\\\nb"}},
	}
	for _, tt := range tests {
		got, err := splitShell(tt.shell, true)
		if err != nil {
			t.Errorf("SplitShell(%q) returned %v", tt.shell, err)
		} else if !slices.Equal(got, tt.want) {
			t.Errorf("SplitShell(%q) = %q, want %q", tt.shell, got, tt.want)
		}
	}

	for _, shell := range []string{"", "   ", "sh 'a", `sh "a`, `sh "a\"`} {
		if got, err := splitShell(shell, true); err == nil {
			t.Errorf("SplitShell(%q) = %q, want an error", shell, got)
		}
	}
}

// On Windows a backslash separates paths, so it's kept as is
func TestSplitShellWithoutEscapes(t *testing.T) {
	tests := []struct {
		shell string
		want  []string
	}{
		{`C:\Windows\System32\cmd.exe /C`, []string{`C:\Windows\System32\cmd.exe`, "/C"}},
		{`"C:\Program Files\Git\bin\bash.exe" -c`, []string{`C:\Program Files\Git\bin\bash.exe`, "-c"}},
		{`powershell -Command`, []string{"powershell", "-Command"}},
	}
	for _, tt := range tests {
		got, err := splitShell(tt.shell, false)
		if err != nil {
			t.Errorf("splitShell(%q) returned %v", tt.shell, err)
		} else if !slices.Equal(got, tt.want) {
			t.Errorf("splitShell(%q) = %q, want %q", tt.shell, got, tt.want)
		}
	}
}
