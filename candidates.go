package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const repositoriesQuery = `query($owner: String!, $endCursor: String) {
	repositoryOwner(login: $owner) {
		repositories(first: 100, after: $endCursor, ownerAffiliations: [OWNER], isArchived: false, orderBy: {field: NAME, direction: ASC}) {
			nodes { name }
			pageInfo { hasNextPage endCursor }
		}
	}
}`

// An ownerSource is one of the owner lists that owner search merges. Its key
// also names its cache file.
type ownerSource struct{ key, query, filter string }

var ownerSources = []ownerSource{
	{
		key: "organizations",
		query: `query($endCursor: String) {
			viewer {
				login
				organizations(first: 100, after: $endCursor) {
					nodes { login }
					pageInfo { hasNextPage endCursor }
				}
			}
		}`,
		filter: ".data.viewer | .login, .organizations.nodes[].login",
	},
	{
		key: "collaborators",
		query: `query($endCursor: String) {
			viewer {
				repositories(first: 100, after: $endCursor, affiliations: [COLLABORATOR, ORGANIZATION_MEMBER]) {
					nodes { owner { login } }
					pageInfo { hasNextPage endCursor }
				}
			}
		}`,
		filter: ".data.viewer.repositories.nodes[].owner.login",
	},
}

// A candidate is a row of the picker: an owner, or a repository with the
// state of its destination.
type candidate struct {
	name  string
	path  string
	state localState
}

// A repoPageMsg carries one page of an owner's repositories.
type repoPageMsg struct {
	generation int
	items      []candidate
	cached     bool    // items come from the saved list
	next       tea.Cmd // loads the next page, or refreshes the saved list
	err        error
}

// An ownerListMsg carries the owners from one source.
type ownerListMsg struct {
	source string
	items  []candidate
	err    error
}

// ghAPI calls the GitHub API through gh, with the token pinned in ctx, if any.
func ghAPI(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, ghPath(), append([]string{"api", "--hostname", githubHost}, args...)...)
	if token, ok := ctx.Value(tokenKey{}).(string); ok {
		cmd.Env = append(cmd.Environ(), "GH_TOKEN="+token)
	}
	return commandOutput(cmd)
}

// fetchOwners returns a command that fetches the owners from src.
func fetchOwners(ctx context.Context, src ownerSource) tea.Cmd {
	return func() tea.Msg {
		raw, err := ghAPI(ctx, "graphql", "--paginate", "-f", "query="+src.query, "--jq", src.filter)
		if err != nil {
			return ownerListMsg{source: src.key, err: err}
		}
		return ownerListMsg{source: src.key, items: ownerCandidates(strings.Fields(raw))}
	}
}

// ownerCandidates returns the valid owner names as candidates.
func ownerCandidates(names []string) []candidate {
	var items []candidate
	for _, name := range names {
		if validOwner(name) {
			items = append(items, candidate{name: name})
		}
	}
	return items
}

// A repoLoad loads the repositories of one owner for one generation of the
// picker.
type repoLoad struct {
	root       string
	owner      string
	generation int
}

// page returns a command that fetches the page of repositories after cursor.
// The pages of one load share index.
func (l repoLoad) page(ctx context.Context, cursor string, index directoryIndex) tea.Cmd {
	return func() tea.Msg {
		items, next, err := l.fetchPage(ctx, cursor, index)
		return repoPageMsg{generation: l.generation, items: items, next: next, err: err}
	}
}

// saved returns a command that checks the saved repository names on disk.
// Its message runs refresh next.
func (l repoLoad) saved(ctx context.Context, names []string, refresh tea.Cmd) tea.Cmd {
	return func() tea.Msg {
		items, err := l.checkAll(ctx, names, make(directoryIndex))
		return repoPageMsg{generation: l.generation, items: items, cached: true, next: refresh, err: err}
	}
}

// fetchPage fetches the page after cursor and checks its repositories on disk.
func (l repoLoad) fetchPage(ctx context.Context, cursor string, index directoryIndex) ([]candidate, tea.Cmd, error) {
	args := []string{"graphql", "-f", "query=" + repositoriesQuery, "-f", "owner=" + l.owner, "--jq", ".data.repositoryOwner.repositories"}
	if cursor != "" {
		args = append(args, "-f", "endCursor="+cursor)
	}
	raw, err := ghAPI(ctx, args...)
	if err != nil {
		return nil, nil, err
	}
	var page struct {
		Nodes    []struct{ Name string }
		PageInfo struct {
			HasNextPage bool
			EndCursor   string
		}
	}
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		return nil, nil, err
	}
	var next tea.Cmd
	if page.PageInfo.HasNextPage {
		end := page.PageInfo.EndCursor
		if end == "" || end == cursor {
			return nil, nil, errors.New("GitHub returned an invalid page cursor")
		}
		next = l.page(ctx, end, index)
	}
	names := make([]string, len(page.Nodes))
	for i, node := range page.Nodes {
		names[i] = node.Name
	}
	items, err := l.checkAll(ctx, names, index)
	return items, next, err
}

// checkAll checks the destinations of the named repositories.
func (l repoLoad) checkAll(ctx context.Context, names []string, index directoryIndex) ([]candidate, error) {
	items := make([]candidate, 0, len(names))
	for _, name := range names {
		item, err := l.check(ctx, name, index)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// check inspects the destination of one repository. A destination that cannot
// be inspected makes the row a conflict rather than failing the list.
func (l repoLoad) check(ctx context.Context, name string, index directoryIndex) (candidate, error) {
	if err := ctx.Err(); err != nil {
		return candidate{}, err
	}
	r, err := parseRepo(l.owner + "/" + name)
	if err != nil {
		return candidate{}, err
	}
	path, err := r.destination(l.root, index)
	state := conflict
	if err == nil {
		state, err = r.inspect(ctx, path)
	}
	if err != nil {
		state, path = conflict, filepath.Join(l.root, r.host, r.path)
	}
	return candidate{name: name, path: path, state: state}, nil
}
