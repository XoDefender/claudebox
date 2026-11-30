package vscode

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const userSettings = `{
	// мой шрифт
	"editor.fontSize": 15,
	"remote.SSH.remotePlatform": {
		"work-box": "linux", // рабочий
	},
	"remote.SSH.defaultExtensions": ["esbenp.prettier-vscode"],
	/* блок */
	"workbench.colorTheme": "Default Dark+",
}
`

// К19: свои ключи дописываются, комментарии и чужие ключи целы, копия есть.
func TestApplyFileKeepsUserSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(userSettings), 0o644)
	changed, bak, err := ApplyFile(path, UserManual, UserEdits()...)
	if err != nil || !changed || bak == "" {
		t.Fatalf("changed=%v bak=%q err=%v", changed, bak, err)
	}
	b, _ := os.ReadFile(bak)
	if string(b) != userSettings {
		t.Fatal("копия не та")
	}
	got, _ := os.ReadFile(path)
	s := string(got)
	for _, want := range []string{"// мой шрифт", "/* блок */", "// рабочий", `"work-box": "linux"`, `"claudebox": "linux"`,
		`"esbenp.prettier-vscode"`, `"anthropic.claude-code"`, `"workbench.colorTheme": "Default Dark+"`} {
		if !strings.Contains(s, want) {
			t.Errorf("нет %q в\n%s", want, s)
		}
	}
	changed, bak, err = ApplyFile(path, UserManual, UserEdits()...)
	if err != nil || changed || bak != "" {
		t.Fatalf("повтор: changed=%v bak=%q err=%v", changed, bak, err)
	}
}

func TestApplyEmptyAndMissing(t *testing.T) {
	out, changed, err := Apply(nil, UserEdits()...)
	if err != nil || !changed {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, `"remote.SSH.remotePlatform": {`) || !strings.Contains(s, `"claudebox": "linux"`) || !strings.Contains(s, `["anthropic.claude-code"]`) {
		t.Fatalf("%s", s)
	}
	path := filepath.Join(t.TempDir(), "Code", "User", "settings.json")
	if changed, _, err := ApplyFile(path, UserManual, UserEdits()...); err != nil || !changed {
		t.Fatalf("новый файл: %v %v", changed, err)
	}
}

// Неразборчивый файл не трогается, ошибка говорит, что дописать руками.
func TestApplyFileUnparsable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	bad := "{ \"a\": 1,, oops"
	os.WriteFile(path, []byte(bad), 0o644)
	_, _, err := ApplyFile(path, UserManual, UserEdits()...)
	var un *UnparsableError
	if !errors.As(err, &un) || !strings.Contains(un.Manual, "remote.SSH.remotePlatform") {
		t.Fatalf("%v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != bad {
		t.Fatal("неразборчивый файл изменён")
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatal("рядом появились файлы")
	}
}

func TestMachineEditsProfile(t *testing.T) {
	out, changed, err := Apply([]byte(`{"terminal.integrated.profiles.linux": {"bash": {"path": "bash"}}}`), MachineEdits("/home/dev/.claudebox/bin/claudebox-session")...)
	if err != nil || !changed {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, `"bash": {"path": "bash"}`) || !strings.Contains(s, `"Claude — долгая задача"`) || !strings.Contains(s, "/home/dev/.claudebox/bin/claudebox-session") {
		t.Fatalf("%s", s)
	}
	_, changed, _ = Apply(out, MachineEdits("/home/dev/.claudebox/bin/claudebox-session")...)
	if changed {
		t.Fatal("повторная правка изменила файл")
	}
}
