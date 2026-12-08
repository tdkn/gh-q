package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestOwnerSwitchAndStaleResults(t *testing.T) {
	m := &picker{
		ctx: context.Background(), generation: 1, owner: "old", width: 80, height: 24,
		repos:  search{query: "a", items: []candidate{{name: "app"}, {name: "apple"}}},
		owners: search{items: []candidate{{name: "cli-team"}}},
	}
	key := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	typeText := func(q string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(q)}) }
	key(tea.KeyTab)
	key(tea.KeyBackspace)
	if m.ownerMode || m.repos.query != "" {
		t.Fatal("Tab, or Backspace with a query, left repository search")
	}
	selectedOwner := func() string {
		rows := m.owners.matches(true)
		if i := m.owners.index; i >= 0 && i < len(rows) {
			return rows[i].name
		}
		return ""
	}
	key(tea.KeyBackspace)
	key(tea.KeyBackspace)
	if !m.ownerMode || selectedOwner() != "old" {
		t.Fatal("owner search must select the owner being left")
	}
	m.Update(ownerListMsg{source: "organizations", items: []candidate{{name: "aaa"}}})
	m.Update(ownerListMsg{source: "collaborators", items: []candidate{{name: "zzz"}}})
	if len(m.owners.items) != 3 || selectedOwner() != "old" {
		t.Fatal(m.owners)
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc}); !m.ownerMode || cmd == nil || cmd() != tea.Quit() {
		t.Fatal("Esc in owner search should quit")
	}
	typeText("cli")
	key(tea.KeyTab)
	defer m.cancelLoad()
	m.Update(repoPageMsg{generation: 1, items: []candidate{{name: "stale"}}})
	if !strings.Contains(m.View(), "Loading cli repositories") {
		t.Fatal(m.View())
	}
	key(tea.KeyEnter)
	if m.chosen != nil {
		t.Fatal(m.chosen)
	}
	m.Update(repoPageMsg{generation: 2, items: []candidate{{name: "go-gh", state: missing}, {name: "gh-pages", state: cloned}, {name: "blocked", state: conflict}}})
	if !strings.Contains(ansi.Strip(m.View()), "Enter Clone") {
		t.Fatal(m.View())
	}
	key(tea.KeyDown)
	if !strings.Contains(m.View(), "Already at") || !strings.Contains(ansi.Strip(m.View()), "Enter Use") {
		t.Fatal(m.View())
	}
	key(tea.KeyDown)
	key(tea.KeyEnter)
	if m.chosen != nil || !strings.Contains(m.View(), "Destination in use") {
		t.Fatal(m.View())
	}
	key(tea.KeyUp)
	key(tea.KeyEnter)
	if m.chosen == nil || m.chosen.path != "cli/gh-pages" {
		t.Fatal(m.chosen)
	}
}

func TestPickerEmptyStates(t *testing.T) {
	for _, tc := range []struct {
		s    search
		want string
	}{
		{search{loading: true}, "Loading cli repositories"},
		{search{}, "No repositories for cli"},
		{search{err: errors.New("offline")}, "offline"},
		{search{query: "x", items: []candidate{{name: "gh"}}}, "No matches"},
	} {
		m := &picker{owner: "cli", width: 80, height: 24, repos: tc.s}
		view := m.View()
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.chosen != nil || !strings.Contains(view, tc.want) || strings.Contains(view, "Clone to") || strings.Contains(view, "Move") {
			t.Fatal(view)
		}
	}
	if s := compactPath("/a/very/long/path/to/repo", 12); ansi.StringWidth(s) > 12 || !strings.HasSuffix(s, "repo") {
		t.Fatal(s)
	}
	if got := ansi.Strip(highlight("sdk", "K")); got != "sdk" {
		t.Fatal(got)
	}
}

func TestInitialOwnerPicker(t *testing.T) {
	m := &picker{ctx: context.Background(), width: 80, height: 24}
	if m.Init() == nil || !m.ownerMode || m.cancelLoad != nil || !strings.Contains(ansi.Strip(m.View()), "Esc Cancel") {
		t.Fatal(m.View())
	}
	m.Update(ownerListMsg{source: "organizations", items: []candidate{{name: "bob"}, {name: "org"}}})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(ownerListMsg{source: "collaborators", items: []candidate{{name: "alice"}, {name: "ORG"}}})
	rows := m.owners.matches(true)
	if len(rows) != 3 || !strings.EqualFold(rows[m.owners.index].name, "org") {
		t.Fatal(rows, m.owners.index)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil || cmd() != tea.Quit() {
		t.Fatal("initial Esc should quit")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	defer m.cancelLoad()
	if m.ownerMode || !strings.EqualFold(m.owner, "org") {
		t.Fatal(m.owner)
	}
}

func TestRepositoryPageIsSelectableBeforeNextPage(t *testing.T) {
	cache := candidateCache(t.TempDir())
	m := &picker{ctx: context.Background(), cache: cache, owner: "cli", width: 80, height: 24}
	if m.Init() == nil || m.ownerMode {
		t.Fatal("explicit owner must skip owner search")
	}
	defer m.cancelLoad()
	page := repoPageMsg{generation: m.generation, items: []candidate{{name: "first"}}, next: func() tea.Msg { return nil }}
	_, next := m.Update(page)
	if next == nil || !strings.Contains(ansi.Strip(m.View()), "↑↓ Move · Enter Clone") {
		t.Fatal(m.View())
	}
	if _, ok := cache.read("repos-cli"); ok {
		t.Fatal("saved a partial repository list")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.chosen == nil || m.chosen.path != "cli/first" {
		t.Fatal(m.chosen)
	}
	m.Update(repoPageMsg{generation: m.generation, items: []candidate{{name: "last"}}})
	if len(m.repos.items) != 2 || m.repos.loading {
		t.Fatal(m.repos)
	}
	if s, ok := cache.read("repos-cli"); !ok || len(s.Names) != 2 {
		t.Fatal(s, ok)
	}
}

func TestLaterPageErrorKeepsLoadedRows(t *testing.T) {
	m := &picker{ctx: context.Background(), owner: "cli", width: 80, height: 24}
	m.Init()
	defer m.cancelLoad()
	m.Update(repoPageMsg{generation: m.generation, items: []candidate{{name: "first"}}, next: func() tea.Msg { return nil }})
	m.Update(repoPageMsg{generation: m.generation, err: errors.New("network down")})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "network down") || !strings.Contains(view, "Enter Clone") {
		t.Fatal(view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.chosen == nil || m.chosen.path != "cli/first" {
		t.Fatal(m.chosen)
	}
}

func TestOldCandidatesRemainSelectableDuringRefresh(t *testing.T) {
	cache := candidateCache(t.TempDir())
	m := &picker{ctx: context.Background(), cache: cache, cachePolicy: cachePolicy{ownerDays: 90, repoDays: 30}, root: t.TempDir()}
	seedCache(t, cache, "organizations", []string{"cli", "old"}, 365*24*time.Hour)
	seedCache(t, cache, "collaborators", []string{"other"}, 365*24*time.Hour)
	if m.Init() == nil || len(m.owners.items) != 3 {
		t.Fatal("expected cached owners and background refresh")
	}
	m.owners.index = 1
	m.Update(ownerListMsg{source: "organizations", items: []candidate{{name: "aaa"}, {name: "old"}}})
	if m.owners.items[m.owners.index].name != "old" || len(m.owners.items) != 3 {
		t.Fatal(m.owners)
	}
	m.Update(ownerListMsg{source: "collaborators", err: errors.New("offline")})
	seedCache(t, cache, "repos-old", []string{"one", "two"}, 365*24*time.Hour)
	path := filepath.Join(m.root, "github.com", "old", "two")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	cached := m.loadRepos("old")()
	defer m.cancelLoad()
	_, refresh := m.Update(cached)
	if refresh == nil || len(m.repos.items) != 2 || m.repos.items[1].state != conflict {
		t.Fatal(m.repos)
	}
	m.repos.index = 1
	m.Update(repoPageMsg{generation: m.generation, items: []candidate{{name: "added"}}, next: func() tea.Msg { return nil }})
	if m.repos.items[m.repos.index].name != "two" {
		t.Fatal(m.repos)
	}
	m.Update(repoPageMsg{generation: m.generation, items: []candidate{{name: "another"}, {name: "two", state: conflict}}})
	if len(m.repos.items) != 3 || m.repos.items[m.repos.index].name != "two" {
		t.Fatal(m.repos)
	}
	m.Update(m.loadRepos("old")())
	defer m.cancelLoad()
	if !m.showingSnapshot || m.repos.loading || len(m.repos.items) != 3 {
		t.Fatal(m.repos)
	}
}

func TestOfflineRepositorySnapshot(t *testing.T) {
	cache := candidateCache(t.TempDir())
	seedCache(t, cache, "repos-cli", []string{"cli"}, 48*time.Hour)
	m := &picker{ctx: context.Background(), cache: cache, cachePolicy: cachePolicy{repoDays: 1}, root: t.TempDir()}
	m.Update(m.loadRepos("cli")())
	defer m.cancelLoad()
	m.Update(repoPageMsg{generation: m.generation, err: errors.New("offline")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.chosen == nil || m.chosen.path != "cli/cli" {
		t.Fatal("refresh failure disabled cached choice")
	}
}

func TestRemovedSelectionRequiresNewChoice(t *testing.T) {
	m := &picker{root: t.TempDir(), owner: "cli", width: 80, height: 24, showingSnapshot: true}
	m.repos = search{query: "tool", items: []candidate{{name: "tool-old"}}}
	before := m.View()
	m.Update(repoPageMsg{items: []candidate{{name: "tool-new"}}, next: func() tea.Msg { return nil }})
	if m.View() != before {
		t.Fatal("partial refresh changed the view")
	}
	m.Update(repoPageMsg{})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.chosen != nil || m.repos.query != "tool" || strings.Contains(ansi.Strip(m.View()), "Enter Clone") {
		t.Fatal("refresh selected a different repository")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.chosen == nil || m.chosen.path != "cli/tool-new" {
		t.Fatal("cannot select refreshed candidate")
	}
}
