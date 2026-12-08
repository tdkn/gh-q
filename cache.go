package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// refreshOnOpen is the cache policy that refreshes a list each time it opens.
const refreshOnOpen = -1

// A cachePolicy holds the number of days to keep each kind of saved list
// before refreshing it, or refreshOnOpen.
type cachePolicy struct{ ownerDays, repoDays int }

// readCachePolicy reads the cache policy from the global Git configuration.
func readCachePolicy(ctx context.Context) (cachePolicy, error) {
	policy := cachePolicy{ownerDays: refreshOnOpen, repoDays: refreshOnOpen}
	for _, setting := range []struct {
		key  string
		days *int
	}{
		{"gh-q.ownerCacheDays", &policy.ownerDays},
		{"gh-q.repoCacheDays", &policy.repoDays},
	} {
		value, err := gitOutput(ctx, "config", "--global", "--includes", "--get", setting.key)
		if isUnset(err) {
			continue
		}
		if err != nil {
			return cachePolicy{}, err
		}
		days, err := strconv.Atoi(value)
		if err != nil || days < 0 {
			return cachePolicy{}, fmt.Errorf("%s must be a non-negative number of days", setting.key)
		}
		*setting.days = days
	}
	return policy, nil
}

// A candidateCache is the directory that holds the saved candidate lists of
// one GitHub credential. The zero value saves nothing.
type candidateCache string

// tokenKey is the context key for the token that pins discovery requests to
// the credential of the open cache.
type tokenKey struct{}

// openCache returns the cache of the credential that gh uses for github.com,
// and a context that pins discovery requests to that credential, even if the
// active gh account changes while the picker runs.
func openCache(ctx context.Context) (context.Context, candidateCache) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ctx, ""
	}
	// gh selects the effective credential, including environment-token
	// overrides. Only its digest is written to disk.
	token, err := exec.CommandContext(ctx, ghPath(), "auth", "token", "--hostname", githubHost).Output()
	if err != nil {
		return ctx, ""
	}
	token = bytes.TrimSpace(token)
	if len(token) == 0 {
		return ctx, ""
	}
	digest := sha256.Sum256(token)
	ctx = context.WithValue(ctx, tokenKey{}, string(token))
	return ctx, candidateCache(filepath.Join(dir, "gh-q", "v1", hex.EncodeToString(digest[:])))
}

// repoListKey returns the cache key of the repository list of owner.
func repoListKey(owner string) string {
	return "repos-" + strings.ToLower(owner)
}

// A snapshot is a saved candidate list.
type snapshot struct {
	Names []string
	Saved time.Time
}

// fresh reports whether s can be used without a refresh when lists are kept
// for days: never with refreshOnOpen, always with 0, and otherwise while s is
// younger than days.
func (s snapshot) fresh(days int) bool {
	if days == refreshOnOpen {
		return false
	}
	age := time.Since(s.Saved)
	return days == 0 || (age >= 0 && int(age/(24*time.Hour)) < days)
}

// file returns the path of the file that holds the list saved under key.
func (c candidateCache) file(key string) string {
	return filepath.Join(string(c), key+".json")
}

// read returns the list saved under key. A missing or invalid file reads as
// no list.
func (c candidateCache) read(key string) (snapshot, bool) {
	if c == "" {
		return snapshot{}, false
	}
	raw, err := os.ReadFile(c.file(key))
	var s snapshot
	if err != nil || json.Unmarshal(raw, &s) != nil || s.Saved.IsZero() || s.Names == nil {
		return snapshot{}, false
	}
	for _, name := range s.Names {
		if !validComponent(name) {
			return snapshot{}, false
		}
	}
	return s, true
}

// write saves the names of items under key. Errors are ignored, because the
// cache only speeds up the picker.
func (c candidateCache) write(key string, items []candidate) {
	if c == "" || os.MkdirAll(string(c), 0o700) != nil {
		return
	}
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item.name
	}
	f, err := os.CreateTemp(string(c), ".snapshot-")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(snapshot{Names: names, Saved: time.Now()})
	if closeErr := f.Close(); err == nil && closeErr == nil {
		// Replace the file at once, so a reader never sees a partial list.
		_ = os.Rename(f.Name(), c.file(key))
	}
}
