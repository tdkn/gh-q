package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// A search is the query, the selection, and the candidates of one list.
type search struct {
	query   string
	index   int // selected row of matches, or -1 after the selection was removed
	items   []candidate
	loading bool
	err     error
}

// matches returns the items whose names contain the query, ignoring case.
// With acceptTyped, a query that is a valid owner name comes first, so an owner
// that is not listed can still be chosen.
func (s search) matches(acceptTyped bool) []candidate {
	query := strings.ToLower(s.query)
	var rows []candidate
	typed := acceptTyped && validOwner(s.query)
	if typed {
		rows = append(rows, candidate{name: s.query})
	}
	for _, item := range s.items {
		name := strings.ToLower(item.name)
		if typed && name == query {
			rows[0] = item
			continue
		}
		if strings.Contains(name, query) {
			rows = append(rows, item)
		}
	}
	return rows
}

// replace swaps in new items and keeps the selection on the same name. The
// index becomes -1 when that name is gone.
func (s *search) replace(items []candidate, acceptTyped bool) {
	rows := s.matches(acceptTyped)
	if s.index < 0 || s.index >= len(rows) {
		s.items = items
		return
	}
	focused := rows[s.index].name
	s.items = items
	s.index = slices.IndexFunc(s.matches(acceptTyped), func(row candidate) bool {
		return strings.EqualFold(row.name, focused)
	})
}

// setQuery changes the query and selects the first match.
func (s *search) setQuery(query string) {
	s.query, s.index = query, 0
}

// A picker is the bubbletea model of the interactive search. It searches the
// repositories of one owner, or owners in owner mode.
type picker struct {
	ctx         context.Context // cancels discovery when the picker exits
	root        string
	cache       candidateCache
	cachePolicy cachePolicy

	owner     string // whose repositories are listed
	ownerMode bool
	repos     search
	owners    search
	chosen    *repository

	// Loading repositories. Messages from an earlier generation are dropped.
	generation      int
	cancelLoad      context.CancelFunc
	showingSnapshot bool        // repos shows the saved list during a refresh
	updatedRepos    []candidate // refreshed pages, applied together at the end

	// Loading owners.
	ownerLists    map[string][]candidate // by source
	pendingOwners int

	width, height int
}

// pick runs the picker and returns the chosen repository, or nil when the
// user cancels.
func pick(ctx context.Context, root, owner string) (*repository, error) {
	policy, err := readCachePolicy(ctx)
	if err != nil {
		return nil, err
	}
	// Standard output carries the result, so the picker uses the terminal.
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("interactive search needs a terminal: %w", err)
	}
	defer tty.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx, cache := openCache(ctx)
	m := &picker{ctx: ctx, root: root, cache: cache, cachePolicy: policy, owner: owner, width: 80, height: 24}
	_, err = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(tty), tea.WithOutput(tty)).Run()
	return m.chosen, err
}

func (m *picker) Init() tea.Cmd {
	if m.owner == "" {
		return m.openOwners()
	}
	return m.loadRepos(m.owner)
}

func (m *picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(1, msg.Width)
		m.height = max(1, msg.Height)
	case tea.KeyMsg:
		return m, m.handleKey(msg)
	case repoPageMsg:
		return m, m.handleRepoPage(msg)
	case ownerListMsg:
		m.handleOwnerList(msg)
	}
	return m, nil
}

// activeSearch returns the search that the picker shows.
func (m *picker) activeSearch() *search {
	if m.ownerMode {
		return &m.owners
	}
	return &m.repos
}

// rows returns the rows that the picker shows.
func (m *picker) rows() []candidate {
	return m.activeSearch().matches(m.ownerMode)
}

func (m *picker) handleKey(msg tea.KeyMsg) tea.Cmd {
	s := m.activeSearch()
	switch msg.Type {
	case tea.KeyCtrlC, tea.KeyEsc:
		return tea.Quit
	case tea.KeyUp:
		s.index = max(0, s.index-1)
	case tea.KeyDown:
		s.index = max(0, min(s.index+1, len(m.rows())-1))
	case tea.KeyBackspace:
		if s.query != "" {
			runes := []rune(s.query)
			s.setQuery(string(runes[:len(runes)-1]))
		} else if !m.ownerMode {
			return m.openOwners()
		}
	case tea.KeyRunes:
		s.setQuery(s.query + strings.Map(printable, string(msg.Runes)))
	case tea.KeyTab:
		// Tab accepts an owner like a completion. Repositories need Enter.
		if m.ownerMode {
			return m.choose()
		}
	case tea.KeyEnter:
		return m.choose()
	}
	return nil
}

// printable drops r unless it is printable, for use with strings.Map.
func printable(r rune) rune {
	if unicode.IsPrint(r) {
		return r
	}
	return -1
}

// choose acts on the selected row. An owner opens its repositories, and a
// repository ends the picker unless its destination is in use.
func (m *picker) choose() tea.Cmd {
	rows := m.rows()
	i := m.activeSearch().index
	if i < 0 || i >= len(rows) {
		return nil
	}
	row := rows[i]
	if m.ownerMode {
		m.ownerMode = false
		return m.loadRepos(row.name)
	}
	if row.state == conflict {
		return nil
	}
	r, err := parseRepo(m.owner + "/" + row.name)
	if err != nil {
		return nil
	}
	m.chosen = &r
	return tea.Quit
}

// loadRepos lists the repositories of owner. A saved list is shown first and
// refreshed in the background unless the cache policy keeps it.
func (m *picker) loadRepos(owner string) tea.Cmd {
	if m.cancelLoad != nil {
		m.cancelLoad()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelLoad = cancel
	m.generation++
	m.owner = owner
	m.repos = search{loading: true}
	m.updatedRepos = nil
	load := repoLoad{root: m.root, owner: owner, generation: m.generation}
	refresh := load.page(ctx, "", make(directoryIndex))
	saved, ok := m.cache.read(repoListKey(owner))
	m.showingSnapshot = ok
	if !ok {
		return refresh
	}
	if saved.fresh(m.cachePolicy.repoDays) {
		refresh = nil
	}
	return load.saved(ctx, saved.Names, refresh)
}

// handleRepoPage applies a page of repositories and returns the command that
// loads the next one.
func (m *picker) handleRepoPage(msg repoPageMsg) tea.Cmd {
	if msg.generation != m.generation {
		return nil
	}
	m.repos.loading = msg.next != nil && !m.showingSnapshot
	if msg.err != nil {
		// A failed refresh leaves the saved list usable.
		if !m.showingSnapshot || msg.cached {
			m.repos.err = msg.err
		}
		return nil
	}
	if msg.cached {
		m.repos.items = append(m.repos.items, msg.items...)
		return msg.next
	}
	if m.showingSnapshot {
		// Replace the saved list only when the refresh is complete, so the
		// rows do not change while its pages arrive.
		m.updatedRepos = append(m.updatedRepos, msg.items...)
		if msg.next == nil {
			m.repos.replace(m.updatedRepos, false)
			m.updatedRepos = nil
			m.showingSnapshot = false
		}
	} else {
		m.repos.items = append(m.repos.items, msg.items...)
	}
	// Save only a complete list. A partial snapshot would hide the rest of the
	// owner's repositories until a later refresh finished.
	if msg.next == nil {
		m.cache.write(repoListKey(m.owner), m.repos.items)
	}
	return msg.next
}

// openOwners switches to owner search and loads the owner lists unless they
// are already loading.
func (m *picker) openOwners() tea.Cmd {
	m.ownerMode = true
	m.owners.setQuery("")
	if m.ownerLists == nil {
		m.ownerLists = make(map[string][]candidate)
	}
	if m.owner != "" {
		// List and select the owner being left, so Tab returns to it.
		m.ownerLists["current"] = []candidate{{name: m.owner}}
		m.mergeOwners()
		m.owners.index = slices.IndexFunc(m.owners.items, func(c candidate) bool {
			return strings.EqualFold(c.name, m.owner)
		})
	}
	if m.pendingOwners > 0 {
		return nil
	}
	m.owners.err = nil
	var cmds []tea.Cmd
	for _, src := range ownerSources {
		if saved, ok := m.cache.read(src.key); ok {
			m.ownerLists[src.key] = ownerCandidates(saved.Names)
			if saved.fresh(m.cachePolicy.ownerDays) {
				continue
			}
		}
		cmds = append(cmds, fetchOwners(m.ctx, src))
	}
	m.pendingOwners = len(cmds)
	m.mergeOwners()
	m.owners.loading = m.pendingOwners > 0 && len(m.ownerLists) == 0
	return tea.Batch(cmds...)
}

func (m *picker) handleOwnerList(msg ownerListMsg) {
	m.pendingOwners--
	if msg.err != nil {
		if _, ok := m.ownerLists[msg.source]; !ok {
			m.owners.err = msg.err
		}
	} else {
		m.ownerLists[msg.source] = msg.items
		m.cache.write(msg.source, msg.items)
	}
	if m.owners.loading || m.pendingOwners == 0 {
		m.mergeOwners()
	}
	m.owners.loading = m.owners.loading && m.pendingOwners > 0
}

// mergeOwners shows the owners of all lists, sorted, with names that differ
// only in case shown once.
func (m *picker) mergeOwners() {
	byName := make(map[string]candidate)
	for _, list := range m.ownerLists {
		for _, item := range list {
			byName[strings.ToLower(item.name)] = item
		}
	}
	owners := slices.SortedFunc(maps.Values(byName), func(a, b candidate) int {
		return cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	m.owners.replace(owners, true)
}
