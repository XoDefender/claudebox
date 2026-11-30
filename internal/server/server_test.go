package server

import (
	"context"
	"strings"
	"testing"
)

func TestLocalRunAndExitCode(t *testing.T) {
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	out, err := Output(ctx, l, `printf '%s' "$HOME"`)
	if err != nil || out != l.Home {
		t.Fatalf("%q %v", out, err)
	}
	out, err = OutputIn(ctx, l, "cat", strings.NewReader("привет"))
	if err != nil || out != "привет" {
		t.Fatalf("%q %v", out, err)
	}
	_, err = Output(ctx, l, "echo oops >&2; exit 7")
	if ExitCode(err) != 7 || !strings.Contains(err.Error(), "oops") {
		t.Fatalf("%v", err)
	}
	if ExitCode(nil) != -1 {
		t.Fatal("ExitCode(nil)")
	}
}

func TestQuote(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	for _, s := range []string{"simple", "with space", "it's", `"$HOME" ; rm -rf /`, "мой проект"} {
		out, err := Output(context.Background(), l, "printf '%s' "+Quote(s))
		if err != nil || out != s {
			t.Errorf("%q → %q (%v)", s, out, err)
		}
	}
}
