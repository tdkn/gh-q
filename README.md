# gh-q

A [GitHub CLI](https://cli.github.com/) extension that finds, clones, and
reuses Git repositories under one root directory. Pick a repository or name
it directly: gh-q clones it on first use and reuses the checkout afterwards.

![gh q choosing the owner cli, filtering its repositories by "gh", and printing the path of the go-gh checkout](docs/demo.svg)

```sh
gh q              # pick a repository, then clone it or reuse its checkout
gh q get cli/cli  # clone cli/cli, or reuse the existing checkout
gh q list         # list the checkouts under the root directory
```

## Features

- **Interactive picker.** Filter an owner's repositories as you type and see
  which ones are already cloned before you choose.
- **Predictable layout.** Every checkout lives at `<root>/<host>/<path>`, the
  same layout as [ghq](https://github.com/x-motemen/ghq).
- **Safe reuse.** A checkout is reused only when its `origin` matches. gh-q
  never fetches, switches branches, or overwrites anything.
- **Fast startup.** Owner and repository lists are cached per account, so
  the picker opens instantly and refreshes them in the background.
- **Script-friendly output.** A successful run prints exactly one path.

## Requirements

- macOS, Linux, or another Unix-like system. Windows is not supported.
- [Git](https://git-scm.com/)
- [GitHub CLI](https://cli.github.com/), signed in to github.com with
  `gh auth login`

## Installation

```sh
gh extension install tdkn/gh-q
```

## Usage

| Command | Description |
| --- | --- |
| `gh q` | Choose an owner, then search its repositories. |
| `gh q --owner OWNER` | Search the repositories of `OWNER`. |
| `gh q get OWNER/REPO` | Clone or reuse a GitHub repository without prompting. |
| `gh q get REMOTE-URL` | Clone or reuse a repository on another host. |
| `gh q list` | List the checkouts under the root directory, offline. |
| `gh q list --exact OWNER/REPO` | Print the checkout whose `origin` is that repository. |
| `gh q list --exact REMOTE-URL` | Print the checkout whose `origin` matches the URL. |

On success, `gh q` and `gh q get` write exactly one absolute path to standard
output, so they work inside command substitution. The picker draws on the
terminal, and clone progress and errors go to standard error. If the picker
is cancelled or a command fails, standard output stays empty.

> [!TIP]
> To move into the checkout as well, add this function to your `.bashrc` or
> `.zshrc` and run `q` in place of `gh q`, for example `q get cli/cli`:
>
> ```sh
> q() { local dir; dir=$(gh q "$@") && cd "$dir"; }
> ```

### Picker

| Key | Action |
| --- | --- |
| Any text | Filter the list. Matching characters are bold. |
| <kbd>↑</kbd> <kbd>↓</kbd> | Move the selection. |
| <kbd>Enter</kbd> | Clone the selected repository, or use its existing checkout. In owner search, choose the selected owner. |
| <kbd>Tab</kbd> | Choose the selected owner in owner search. |
| <kbd>Backspace</kbd> | Delete a character. With an empty query, search owners instead of repositories. |
| <kbd>Esc</kbd>, <kbd>Ctrl</kbd>+<kbd>C</kbd> | Cancel. |

Owner search lists your account, your organizations, and the owners
of repositories you collaborate on. A valid owner name you type
can be selected even when it is not listed.

Rows are marked `✓ cloned` when the checkout exists, and `! conflict` when
the destination holds something else. The line below the list shows the
destination before you confirm. Archived repositories are not listed.

## Configuration

gh-q reads its settings from your global Git configuration.

| Key | Default | Description |
| --- | --- | --- |
| `gh-q.root` | `~/ghq` | Absolute path of the root directory. |
| `gh-q.ownerCacheDays` | Not set | Days to keep the owner list before refreshing it. |
| `gh-q.repoCacheDays` | Not set | Days to keep each repository list before refreshing it. |

```sh
git config --global gh-q.root ~/src
git config --global gh-q.ownerCacheDays 90
git config --global gh-q.repoCacheDays 30
```

When a cache setting is not set, the list is refreshed each time it opens.
Set it to `0` to turn off automatic refresh for that list.

## How it works

### Directory layout

Checkouts live at `<root>/<host>/<path>`, for example
`~/ghq/github.com/cli/cli`. For other hosts, the whole path of the remote URL
is kept, including nested groups. The root defaults to `~/ghq`, the default
root of ghq, so existing ghq checkouts are reused as they are.

### Reusing checkouts

A destination is reused when it is the top of a Git work tree and its `origin`
points to the requested repository. SSH and HTTPS URLs of the same repository
match, and GitHub owner and repository names are compared case-insensitively.
gh-q never fetches or switches branches in a reused checkout. When the
destination holds anything else, gh-q exits with an error and leaves it
untouched.

### Cache

The picker saves owner and repository names in the user cache directory, in
a folder named after a SHA-256 digest of the active GitHub token, so each
account has its own lists and the token itself is never written to disk.
Saved names never expire, so the picker shows the last lists immediately and
still works offline. Whether a repository is cloned is always read from disk.

When a list is due for a refresh, gh-q shows the saved names and fetches the
latest list in the background. A refreshed list is applied once all of its
pages arrive. The selection stays on the same repository, or is cleared when
that repository no longer exists.

## Development

Build the extension and install it from the working tree:

```sh
go test ./...
go build
gh extension install .
```

The installed extension runs the `gh-q` binary in this directory, so rebuild
it after changing the source.

[release-please](https://github.com/googleapis/release-please) keeps a release
pull request up to date with the Conventional Commits merged into `main`.
Merging it tags the version and publishes release binaries with
[gh-extension-precompile](https://github.com/cli/gh-extension-precompile).
The target platforms are listed in `scripts/build.sh`.

## License

[MIT](LICENSE)
