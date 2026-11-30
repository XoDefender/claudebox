package claudecfg

import (
	"strings"
	"testing"
)

func TestLooksLocal(t *testing.T) {
	local := []string{"~/.claude/hooks/x.sh", "bash /Users/me/x.sh", `C:\Users\me\x.cmd`, "node $HOME/x.js", "%USERPROFILE%\\x", "Read(/Users/me/**)", "/Volumes/disk/x", "/opt/homebrew/bin/jq ."}
	for _, s := range local {
		if !LooksLocal(s) {
			t.Errorf("не распознано как путь компьютера: %q", s)
		}
	}
	notLocal := []string{"npx prettier --write", "Bash(npm run test:*)", "https://example.com/a/b", "jq -r .tool_input.file_path", "opus", "WebFetch(domain:docs.anthropic.com)"}
	for _, s := range notLocal {
		if LooksLocal(s) {
			t.Errorf("ложно распознано как путь: %q", s)
		}
	}
}

func TestMergeKeepsServerKeys(t *testing.T) {
	server := map[string]any{"a": 1.0, "env": map[string]any{"S": "1"}, "list": []any{"x"}}
	local := map[string]any{"b": 2.0, "env": map[string]any{"L": "2"}, "list": []any{"x", "y"}, "a": 3.0}
	m := Merge(server, local)
	if m["a"] != 3.0 || m["b"] != 2.0 {
		t.Fatalf("%v", m)
	}
	env := m["env"].(map[string]any)
	if env["S"] != "1" || env["L"] != "2" {
		t.Fatalf("%v", env)
	}
	if l := m["list"].([]any); len(l) != 2 {
		t.Fatalf("%v", l)
	}
}

func TestFilterEmptyHooksRemoved(t *testing.T) {
	s := map[string]any{"hooks": map[string]any{"Stop": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "~/x.sh"}}}}}}
	out, dropped := Filter(s)
	if _, ok := out["hooks"]; ok {
		t.Fatalf("пустые хуки остались: %v", out)
	}
	if len(dropped) != 1 || !strings.Contains(dropped[0], "~/x.sh") {
		t.Fatalf("%v", dropped)
	}
}
