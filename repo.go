package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	githubHost = "github.com"

	// stagingPrefix starts the name of the temporary directory that a clone
	// is made in before it is moved into place.
	stagingPrefix = ":gh-q-"
)

var errInvalidRepo = errors.New("expected OWNER/REPO or an HTTP(S) or SSH repository URL")

var (
	ownerPattern     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	componentPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	hostPattern      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	scpRemotePattern = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?([A-Za-z0-9.-]+):([^/].*)$`)
)

// defaultPorts maps each supported URL scheme to its default port.
var defaultPorts = map[string]string{"https": "443", "http": "80", "ssh": "22"}

// A repository identifies a repository on a Git host.
type repository struct {
	host   string // lowercase, with the port unless it is the default
	path   string // OWNER/REPO on GitHub, or the whole URL path elsewhere
	remote string // the argument it was parsed from
}

// validOwner reports whether s is a valid GitHub owner name.
func validOwner(s string) bool { return ownerPattern.MatchString(s) }

// validComponent reports whether s is safe to use as one directory name of a
// checkout path.
func validComponent(s string) bool {
	return componentPattern.MatchString(s) && s != "." && s != ".." && !strings.EqualFold(s, ".git")
}

// hasControl reports whether s contains a control character.
func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

// isRemoteURL reports whether s is a URL or an SCP-style remote rather than an
// OWNER/REPO name.
func isRemoteURL(s string) bool {
	return strings.Contains(s, "://") || scpRemotePattern.MatchString(s)
}

// parseRepo parses OWNER/REPO, which names a GitHub repository, or an HTTP(S),
// SSH, or SCP-style remote URL.
func parseRepo(arg string) (repository, error) {
	if strings.ContainsAny(arg, `\?#`) || hasControl(arg) {
		return repository{}, errInvalidRepo
	}
	host, path := githubHost, strings.TrimSuffix(arg, "/")
	if isRemoteURL(arg) {
		var ok bool
		if host, path, ok = splitRemote(arg); !ok {
			return repository{}, errInvalidRepo
		}
		path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	}
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if !validComponent(part) {
			return repository{}, errInvalidRepo
		}
	}
	if host == githubHost && (len(parts) != 2 || !validOwner(parts[0])) {
		return repository{}, errInvalidRepo
	}
	return repository{host: host, path: path, remote: arg}, nil
}

// splitRemote returns the normalized host and the path of a remote URL.
func splitRemote(remote string) (host, path string, ok bool) {
	if !strings.Contains(remote, "://") {
		m := scpRemotePattern.FindStringSubmatch(remote)
		if m == nil {
			return "", "", false
		}
		host = strings.ToLower(m[1])
		return host, m[2], hostPattern.MatchString(host)
	}
	u, err := url.Parse(remote)
	if err != nil || !hostPattern.MatchString(u.Hostname()) {
		return "", "", false
	}
	defaultPort, ok := defaultPorts[u.Scheme]
	if !ok {
		return "", "", false
	}
	if u.User != nil {
		// Only SSH URLs may name a user, and no URL may carry a password.
		if _, hasPassword := u.User.Password(); hasPassword || u.Scheme != "ssh" {
			return "", "", false
		}
	}
	host = strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" && port != defaultPort {
		host = net.JoinHostPort(host, port)
	}
	return host, strings.TrimPrefix(u.Path, "/"), true
}

// same reports whether r and other are the same repository. GitHub names are
// case-insensitive.
func (r repository) same(other repository) bool {
	if r.host != other.host {
		return false
	}
	if r.host == githubHost {
		return strings.EqualFold(r.path, other.path)
	}
	return r.path == other.path
}

// ghPath returns the gh that started this extension, which might not be on PATH.
func ghPath() string {
	return cmp.Or(os.Getenv("GH_PATH"), "gh")
}

// gitOutput runs git and returns its standard output without the final
// newline.
func gitOutput(ctx context.Context, args ...string) (string, error) {
	return commandOutput(exec.CommandContext(ctx, "git", args...))
}

// commandOutput runs cmd and returns its standard output without the final
// newline. The error includes what the command wrote to standard error.
func commandOutput(cmd *exec.Cmd) (string, error) {
	b, err := cmd.Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		return "", fmt.Errorf("%s: %s: %w", filepath.Base(cmd.Path), strings.TrimSpace(string(exitErr.Stderr)), err)
	}
	return strings.TrimSuffix(string(b), "\n"), err
}

// isUnset reports whether git config failed because the key is not set.
func isUnset(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 1
}

// repositoryRoot returns the root directory set by gh-q.root, or ~/ghq.
func repositoryRoot(ctx context.Context) (string, error) {
	root, err := gitOutput(ctx, "config", "--global", "--includes", "--null", "--path", "--get-all", "gh-q.root")
	switch {
	case isUnset(err):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, "ghq")
	case err != nil:
		return "", err
	default:
		root = strings.TrimSuffix(root, "\x00")
	}
	// More than one value leaves a NUL separator, which hasControl rejects.
	if !filepath.IsAbs(root) || hasControl(root) {
		return "", errors.New("gh-q.root must contain exactly one absolute path")
	}
	return filepath.Clean(root), nil
}

// localState describes what is at the destination of a repository.
type localState int

const (
	missing  localState = iota // nothing yet
	cloned                     // a checkout of the repository
	conflict                   // anything else
)

// A directoryIndex caches directory listings, grouped by lowercase name, while
// one owner's repositories are listed. A nil index reads each directory again,
// so a confirmed choice sees changes made since the list was loaded.
type directoryIndex map[string]map[string][]string

// spelling returns the entry of dir named part, or else the first entry whose
// name matches part ignoring case, or "" when there is none.
func (index directoryIndex) spelling(dir, part string) (string, error) {
	names, ok := index[dir]
	if !ok {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		names = make(map[string][]string, len(entries))
		for _, entry := range entries {
			key := strings.ToLower(entry.Name())
			names[key] = append(names[key], entry.Name())
		}
		if index != nil {
			index[dir] = names
		}
	}
	matches := names[strings.ToLower(part)]
	switch {
	case slices.Contains(matches, part):
		return part, nil
	case len(matches) > 0:
		return matches[0], nil
	}
	return "", nil
}

// destination returns the checkout path of r under root, which is
// root/host/path. For GitHub, existing directories are reused even when their
// names differ in case, and the path uses their spelling on disk. The listing
// is read even when the path as written exists, because a case-insensitive
// filesystem finds it under any spelling.
func (r repository) destination(root string, index directoryIndex) (string, error) {
	dir := root
	parts := strings.Split(r.host+"/"+r.path, "/")
	for i, part := range parts {
		if r.host == githubHost {
			spelling, err := index.spelling(dir, part)
			if err != nil {
				return "", err
			}
			part = cmp.Or(spelling, part)
		}
		path := filepath.Join(dir, part)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return filepath.Join(append([]string{dir}, parts[i:]...)...), nil
		}
		if err != nil {
			return "", err
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("destination parent is not a directory: %s", path)
		}
		dir = path
	}
	return dir, nil
}

// isWorkTreeTop reports whether path is the top directory of a Git work tree.
func isWorkTreeTop(ctx context.Context, path string) bool {
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return false
	}
	top, err := gitOutput(ctx, "-C", path, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	topInfo, err := os.Stat(top)
	if err != nil {
		return false
	}
	pathInfo, err := os.Stat(path)
	return err == nil && os.SameFile(topInfo, pathInfo)
}

// inspect reports what is at path, the destination of r.
func (r repository) inspect(ctx context.Context, path string) (localState, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return missing, nil
	}
	if err != nil {
		return conflict, err
	}
	if !info.IsDir() || !isWorkTreeTop(ctx, path) {
		return conflict, nil
	}
	// Read the configured URL, not the one Git uses, so the repository keeps
	// its identity when an insteadOf rule points the transport at a mirror.
	origin, err := gitOutput(ctx, "-C", path, "config", "--get", "remote.origin.url")
	if err != nil || !isRemoteURL(origin) {
		return conflict, nil
	}
	if other, err := parseRepo(origin); err != nil || !r.same(other) {
		return conflict, nil
	}
	return cloned, nil
}

// get returns the checkout of r under root and clones it first when the
// destination is empty. The clone is made in a temporary directory next to
// the destination and moved into place only after its origin is checked.
func (r repository) get(ctx context.Context, root string) (string, error) {
	path, err := r.destination(root, nil)
	if err != nil {
		return "", err
	}
	state, err := r.inspect(ctx, path)
	switch {
	case err != nil:
		return "", err
	case state == cloned:
		return path, nil
	case state == conflict:
		return "", fmt.Errorf("destination in use: %s", path)
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, stagingPrefix)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	// A relative destination keeps the temporary path out of Git's progress output.
	name := filepath.Base(path)
	stage := filepath.Join(tmp, name)
	cmd := r.cloneCommand(ctx, name)
	cmd.Dir = tmp
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("clone failed: %w", err)
	}
	if state, err := r.inspect(ctx, stage); err != nil || state != cloned {
		return "", errors.New("clone did not produce the requested checkout")
	}
	if err := os.Rename(stage, path); err != nil {
		// Another gh q may have published the same checkout first.
		if state, _ := r.inspect(ctx, path); state == cloned {
			return path, nil
		}
		return "", fmt.Errorf("publish checkout: %w", err)
	}
	return path, nil
}

// cloneCommand returns the command that clones r into dir. GitHub
// repositories are cloned by name, because gh applies its git_protocol
// setting only to names, not to URLs. --origin overrides
// clone.defaultRemoteName, because checkouts are identified by their origin.
func (r repository) cloneCommand(ctx context.Context, dir string) *exec.Cmd {
	if r.host == githubHost {
		if strings.HasPrefix(dir, "-") {
			dir = "./" + dir
		}
		return exec.CommandContext(ctx, ghPath(), "repo", "clone", githubHost+"/"+r.path, dir, "--", "--origin", "origin")
	}
	return exec.CommandContext(ctx, "git", "clone", "--origin", "origin", "--", r.remote, dir)
}

// listCheckouts returns the sorted paths of the work trees under root. The
// paths start with root as written, even when it is a symbolic link.
func listCheckouts(ctx context.Context, root string) ([]string, error) {
	physical, err := filepath.EvalSymlinks(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	err = filepath.WalkDir(physical, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if d.Name() == ".git" || strings.HasPrefix(d.Name(), stagingPrefix) {
			return fs.SkipDir
		}
		if path == physical || !isWorkTreeTop(ctx, path) {
			return ctx.Err()
		}
		rel, err := filepath.Rel(physical, path)
		if err != nil {
			return err
		}
		display := filepath.Join(root, rel)
		if hasControl(display) {
			return errors.New("checkout path contains a control character")
		}
		paths = append(paths, display)
		return fs.SkipDir
	})
	slices.Sort(paths)
	return paths, err
}
