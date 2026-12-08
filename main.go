// Command gh-q is the GitHub CLI extension behind gh q. It finds, clones, and
// reuses Git repositories under one root directory and prints the path of the
// checkout.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

const usage = `Usage: gh q [--owner OWNER]
       gh q get OWNER/REPO|REMOTE-URL
       gh q list [--exact OWNER/REPO|REMOTE-URL]`

func main() {
	// Cancel on Ctrl+C, SIGTERM, or a closed terminal instead of exiting at
	// once, so deferred cleanup, such as removing a partial clone, still runs.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	out, err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gh q:", err)
		os.Exit(1)
	}
	for _, line := range out {
		fmt.Println(line)
	}
}

// run runs the command line and returns the lines to print.
func run(ctx context.Context, args []string) ([]string, error) {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		return []string{usage}, nil
	}
	root, err := repositoryRoot(ctx)
	if err != nil {
		return nil, err
	}
	switch {
	case len(args) == 0:
		return asLines(pickAndGet(ctx, root, ""))
	case len(args) == 2 && args[0] == "--owner" && validOwner(args[1]):
		return asLines(pickAndGet(ctx, root, args[1]))
	case len(args) == 2 && args[0] == "get":
		return asLines(getRepo(ctx, root, args[1]))
	case len(args) == 1 && args[0] == "list":
		return listCheckouts(ctx, root)
	case len(args) == 3 && args[0] == "list" && args[1] == "--exact":
		return asLines(findCheckout(ctx, root, args[2]))
	default:
		return nil, errors.New(usage)
	}
}

// asLines turns the result of a command that prints one path into output
// lines. An empty path prints nothing.
func asLines(path string, err error) ([]string, error) {
	if err != nil || path == "" {
		return nil, err
	}
	return []string{path}, nil
}

// pickAndGet lets the user choose a repository and then gets it. It returns
// "" when the user cancels.
func pickAndGet(ctx context.Context, root, owner string) (string, error) {
	r, err := pick(ctx, root, owner)
	if err != nil || r == nil {
		return "", err
	}
	return r.get(ctx, root)
}

// getRepo gets the repository named by arg.
func getRepo(ctx context.Context, root, arg string) (string, error) {
	r, err := parseRepo(arg)
	if err != nil {
		return "", err
	}
	return r.get(ctx, root)
}

// findCheckout returns the existing checkout of the repository named by arg,
// or "" when there is none.
func findCheckout(ctx context.Context, root, arg string) (string, error) {
	r, err := parseRepo(arg)
	if err != nil {
		return "", err
	}
	path, err := r.destination(root, nil)
	if err != nil {
		return "", err
	}
	if state, err := r.inspect(ctx, path); state != cloned {
		return "", err
	}
	return path, nil
}
