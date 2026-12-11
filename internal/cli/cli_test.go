package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"claudebox/internal/config"
	"claudebox/internal/ops"
)

func testCLIEnv(t *testing.T) ops.Env {
	t.Helper()
	dir := t.TempDir()
	return ops.Env{
		SSHDir:    filepath.Join(dir, ".ssh"),
		ClaudeDir: filepath.Join(dir, ".claude"),
		Store:     config.Store{Dir: filepath.Join(dir, "config")},
		Hostname:  "test-pc",
	}
}

func TestUsageListsAccountAndSetup(t *testing.T) {
	var out bytes.Buffer
	a := &app{t: &Term{out: &out}, ops: ops.New(testCLIEnv(t))}
	a.usage()
	got := out.String()
	if !strings.Contains(got, "claudebox account [адрес]") {
		t.Errorf("в справке нет команды account:\n%s", got)
	}
	if !strings.Contains(got, "claudebox setup [адрес]") {
		t.Errorf("в справке нет команды setup:\n%s", got)
	}
}

func TestAccountWithoutAddrNoTTY(t *testing.T) {
	env := testCLIEnv(t)
	if code := Run([]string{"account"}, env); code != 1 {
		t.Fatalf("claudebox account без адреса и без терминала: код %d, ждали 1", code)
	}
}
