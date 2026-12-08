package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func seedCache(t *testing.T, cache candidateCache, key string, names []string, age time.Duration) {
	t.Helper()
	data, err := json.Marshal(snapshot{Names: names, Saved: time.Now().Add(-age)})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(cache.file(key), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotsFollowEffectiveCredential(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("XDG_CACHE_HOME", home)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$GH_TOKEN\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GH_TOKEN", "first")
	ctx, first := openCache(context.Background())
	first.write("organizations", []candidate{{name: "first-org"}})
	t.Setenv("GH_TOKEN", "second")
	_, second := openCache(context.Background())
	if first == "" || second == "" || first == second || ctx.Value(tokenKey{}) != "first" {
		t.Fatal("expected isolated credentials")
	}
	if _, ok := second.read("organizations"); ok {
		t.Fatal("different credential reused first snapshot")
	}
}

func TestCachePolicyDefaultsAndOverrides(t *testing.T) {
	isolatedHome(t)
	cache := candidateCache(t.TempDir())
	ctx := context.Background()
	seedCache(t, cache, "organizations", []string{"cli"}, 10*365*24*time.Hour)
	seedCache(t, cache, "collaborators", []string{}, 10*365*24*time.Hour)
	seedCache(t, cache, "repos-cli", []string{"tool"}, 10*365*24*time.Hour)
	check := func(wantOwners, wantRepos bool) {
		t.Helper()
		policy, err := readCachePolicy(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m := &picker{ctx: ctx, root: t.TempDir(), cache: cache, cachePolicy: policy}
		if cmd := m.openOwners(); (cmd != nil) != wantOwners {
			t.Fatalf("unexpected owner refresh for %+v", policy)
		}
		_, next := m.Update(m.loadRepos("cli")())
		defer m.cancelLoad()
		if (next != nil) != wantRepos || len(m.repos.items) != 1 {
			t.Fatalf("unexpected repository refresh for %+v", policy)
		}
	}
	check(true, true)
	seedCache(t, cache, "organizations", []string{"cli"}, 0)
	seedCache(t, cache, "collaborators", []string{}, 0)
	seedCache(t, cache, "repos-cli", []string{"tool"}, 0)
	check(true, true)
	git(t, "config", "--global", "gh-q.ownerCacheDays", "4000")
	check(false, true)
	git(t, "config", "--global", "gh-q.ownerCacheDays", "0")
	git(t, "config", "--global", "gh-q.repoCacheDays", "30")
	check(false, false)
	for _, bad := range []string{"-1", "abc"} {
		git(t, "config", "--global", "gh-q.repoCacheDays", bad)
		if _, err := readCachePolicy(ctx); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
