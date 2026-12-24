package gitgen

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A cancel must reach git as an interrupt, not a kill: git removes the lock
// files it holds (index.lock, refs/...lock) on SIGINT, and a SIGKILL would leave
// them for the next run to trip over.
func TestRunInterruptsGitOnCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	bin := t.TempDir()
	ready, mark := filepath.Join(t.TempDir(), "ready"), filepath.Join(t.TempDir(), "interrupted")
	script := "#!/bin/sh\n" +
		"trap 'echo x > \"$GITGEN_MARK\"; exit 130' INT\n" +
		"echo x > \"$GITGEN_READY\"\n" +
		"while :; do sleep 0.05; done\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("GITGEN_READY", ready)
	t.Setenv("GITGEN_MARK", mark)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := repo{dir: t.TempDir()}.git(ctx, "add", "-A")
		done <- err
	}()
	deadline := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the stub git did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a canceled git reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("git was not stopped by the cancel")
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("git did not get SIGINT (it was killed): %v", err)
	}
}
