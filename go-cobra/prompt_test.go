//go:build unix || windows

package kitupcobra

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestCanceledInstallReleasesPromptInput(t *testing.T) {
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer out.Close()
	cmd := NewSkillCommand(Options{
		AppID:    "example-cli",
		Bundle:   basicBundle(),
		Home:     t.TempDir(),
		StdinTTY: true,
		In:       in,
		Out:      io.Discard,
	})
	cmd.SetArgs([]string{"install", "--scope", "user", "--agent", "codex"})
	cmd.SilenceErrors = true
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	timeout := time.AfterFunc(2*time.Second, func() { out.Close() })
	defer timeout.Stop()
	if err := cmd.ExecuteContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("install returned %v, want context.DeadlineExceeded", err)
	}
	if _, err := out.WriteString("next\n"); err != nil {
		t.Fatal(err)
	}
	out.Close()
	if line, err := io.ReadAll(in); err != nil || string(line) != "next\n" {
		t.Fatalf("read after cancellation returned %q, %v", line, err)
	}
}
