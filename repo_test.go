package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func git(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, b, err)
	}
	return strings.TrimSpace(string(b))
}

func isolatedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GH_PATH", "")
	return home
}

func TestCheckoutIdentityAndExactLookup(t *testing.T) {
	home := isolatedHome(t)
	ctx := context.Background()
	root := filepath.Join(home, "projects")
	git(t, "config", "--global", "gh-q.root", root)
	for _, tc := range []struct{ path, origin, input string }{
		{"github.com/CLI/Tool", "git@github.com:CLI/Tool.git", "cli/tool"},
		{"git.example.org/Group/Sub/Tool", "git@git.example.org:Group/Sub/Tool.git", "https://git.example.org/Group/Sub/Tool"},
	} {
		path := filepath.Join(root, tc.path)
		git(t, "init", "-q", "-b", "work", path)
		git(t, "-C", path, "remote", "add", "origin", tc.origin)
		if err := os.WriteFile(filepath.Join(path, "dirty"), []byte("work"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"get", tc.input}, {"list", "--exact", tc.input}} {
			got, err := run(ctx, args)
			if err != nil || len(got) != 1 || got[0] != path {
				t.Fatalf("%v: %v %v, want %s", args, got, err, path)
			}
		}
		if git(t, "-C", path, "branch", "--show-current") != "work" || git(t, "-C", path, "status", "--porcelain") != "?? dirty" {
			t.Fatal("checkout changed")
		}
	}
	got, err := run(ctx, []string{"list"})
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	for _, input := range []string{"other/tool", "https://git.example.org/group/sub/tool", "https://other.example.org/Group/Sub/Tool"} {
		got, err := run(ctx, []string{"list", "--exact", input})
		if err != nil || len(got) != 0 {
			t.Fatal(input, got, err)
		}
	}
}

func TestSpellingPrefersExactName(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := directoryIndex(nil).spelling(dir, "tool"); err != nil || got != "Tool" {
		t.Fatal(got, err)
	}
	if err := os.Mkdir(filepath.Join(dir, "tool"), 0o755); err != nil {
		t.Skip("the filesystem ignores case")
	}
	for _, name := range []string{"Tool", "tool"} {
		if got, err := directoryIndex(nil).spelling(dir, name); err != nil || got != name {
			t.Fatal(name, got, err)
		}
	}
}

func TestCloneAndConcurrentPublication(t *testing.T) {
	home := isolatedHome(t)
	ctx := context.Background()
	source := filepath.Join(home, "source.git")
	git(t, "init", "-q", "--bare", source)
	url := "https://git.example.org/group/demo.git"
	git(t, "config", "--global", "url.file://"+source+".insteadOf", url)
	git(t, "config", "--global", "clone.defaultRemoteName", "upstream")
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := run(ctx, []string{"get", url})
			if err != nil || !slices.Equal(got, []string{filepath.Join(home, "ghq/git.example.org/group/demo")}) {
				t.Errorf("clone: %v %v", got, err)
			}
		}()
	}
	wg.Wait()
	// Force Git to fail locally without contacting a server.
	bad := "https://git.example.org/group/missing.git"
	git(t, "config", "--global", "url.file://"+filepath.Join(home, "absent")+".insteadOf", bad)
	got, err := run(ctx, []string{"get", bad})
	if err == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	entries, err := os.ReadDir(filepath.Join(home, "ghq/git.example.org/group"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "demo" {
		t.Fatal(entries, err)
	}
}

func TestGitHubCloneThroughGH(t *testing.T) {
	home := isolatedHome(t)
	gh := filepath.Join(home, "gh")
	script := `#!/bin/sh
[ "$1 $2 $5 $6 $7" = "repo clone -- --origin origin" ] || exit 1
case "$3 $4" in
  "github.com/cli/tool tool"|"github.com/cli/-tool ./-tool") ;;
  *) exit 1 ;;
esac
git init -q "$4" && git -C "$4" remote add origin "git@github.com:${3#github.com/}.git"
`
	if err := os.WriteFile(gh, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_PATH", gh)
	for _, name := range []string{"tool", "-tool"} {
		got, err := run(context.Background(), []string{"get", "cli/" + name})
		if err != nil || !slices.Equal(got, []string{filepath.Join(home, "ghq/github.com/cli", name)}) {
			t.Fatal(got, err)
		}
	}
}

func TestInvalidInputsAndConflicts(t *testing.T) {
	home := isolatedHome(t)
	ctx := context.Background()
	for _, input := range []string{"../x", "a/..", "-a/repo", "a/b/c", "https://git.example.org/g/%2e%2e/x", "ssh://-unsafe/g/r", "a/b\nx"} {
		if _, err := parseRepo(input); err == nil {
			t.Fatal(input)
		}
	}
	dir := filepath.Join(home, "ghq/github.com/example/repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"", "git@github.com:other/repo.git", "example/repo"} {
		if origin != "" {
			git(t, "init", "-q", dir)
			git(t, "-C", dir, "config", "remote.origin.url", origin)
		}
		got, err := run(ctx, []string{"get", "example/repo"})
		if err == nil || len(got) != 0 {
			t.Fatal(origin, got, err)
		}
	}
	for _, value := range []string{"relative", filepath.Join(home, "second")} {
		git(t, "config", "--global", "--add", "gh-q.root", value)
		if _, err := repositoryRoot(ctx); err == nil {
			t.Fatal(value)
		}
	}
}

func TestRootFromIncludedConfig(t *testing.T) {
	home := isolatedHome(t)
	included := filepath.Join(home, "included.gitconfig")
	root := filepath.Join(home, "src")
	git(t, "config", "--file", included, "gh-q.root", root)
	git(t, "config", "--global", "include.path", included)
	got, err := repositoryRoot(context.Background())
	if err != nil || got != root {
		t.Fatal(got, err)
	}
}
