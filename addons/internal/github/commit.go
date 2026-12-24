package github

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"unicode/utf8"
)

// Change is files to write into the registry's repository by path, nil to delete one.
type Change map[string][]byte

// Paths are the paths of the change, sorted.
func (ch Change) Paths() []string { return slices.Sorted(maps.Keys(ch)) }

// CommitMain puts one commit on main on top of base, the commit the run read the registry at. If
// main has moved since, the update is refused (no force) and the next run does it again.
func (c *Client) CommitMain(ctx context.Context, base, message string, files Change) (string, error) {
	sha, err := c.commit(ctx, base, message, files)
	if err != nil {
		return "", err
	}
	return sha, c.setBranch(ctx, "main", sha, false)
}

func (c *Client) setBranch(ctx context.Context, branch, sha string, force bool) error {
	return c.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/git/refs/heads/%s", c.Registry, branch), map[string]any{"sha": sha, "force": force}, nil)
}

// commit makes one commit of the files on top of parent and gives its sha.
func (c *Client) commit(ctx context.Context, parent, message string, files Change) (string, error) {
	tree, err := treeOf(files)
	if err != nil {
		return "", err
	}
	var top struct {
		Tree object `json:"tree"`
	}
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/git/commits/%s", c.Registry, parent), nil, &top); err != nil {
		return "", err
	}
	var made object
	if err := c.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/git/trees", c.Registry), map[string]any{"base_tree": top.Tree.SHA, "tree": tree}, &made); err != nil {
		return "", err
	}
	var commit object
	err = c.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/git/commits", c.Registry),
		map[string]any{"message": message, "tree": made.SHA, "parents": []string{parent}}, &commit)
	return commit.SHA, err
}

// object is a Git object by its sha.
type object struct {
	SHA string `json:"sha"`
}

// treeOf is the change as the API takes it: a file is its content, a deletion a null sha.
func treeOf(files Change) ([]map[string]any, error) {
	tree := make([]map[string]any, 0, len(files))
	for _, path := range files.Paths() {
		item := map[string]any{"path": path, "mode": "100644", "type": "blob"}
		switch body := files[path]; {
		case body == nil:
			item["sha"] = nil
		case !utf8.Valid(body):
			// It goes as a JSON text, which would change the bytes an author signed.
			return nil, fmt.Errorf("%s is not UTF-8", path)
		default:
			item["content"] = string(body)
		}
		tree = append(tree, item)
	}
	return tree, nil
}
