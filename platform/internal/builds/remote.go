package builds

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// ErrBranchNotFound means the repository has no such branch.
var ErrBranchNotFound = errors.New("branch not found")

// CheckRepoURL accepts http(s) clone URLs. SSH remotes aren't supported:
// private repositories use a token instead.
func CheckRepoURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("repository must be an https:// clone URL, like https://github.com/you/app.git")
	}
	if u.User != nil {
		return fmt.Errorf("put credentials in the token field, not the repository URL")
	}
	return nil
}

// credentials turns the stored token ("user:token" or a bare token) into
// basic auth, as the build script does.
func credentials(token string) (user, pass string) {
	if token == "" {
		return "", ""
	}
	if u, p, ok := strings.Cut(token, ":"); ok {
		return u, p
	}
	return "x-access-token", token
}

// Head finds the commit at the tip of branch with git's smart HTTP
// protocol (the ref advertisement of `git ls-remote`).
func Head(ctx context.Context, client *http.Client, repo, branch, token string) (string, error) {
	refs, _, err := lsRemote(ctx, client, repo, token)
	if err != nil {
		return "", err
	}
	sha, ok := refs["refs/heads/"+branch]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrBranchNotFound, branch)
	}
	return sha, nil
}

// Branches lists the repository's branches and its default branch (what
// HEAD points at).
func Branches(ctx context.Context, client *http.Client, repo, token string) (branches []string, def string, err error) {
	refs, head, err := lsRemote(ctx, client, repo, token)
	if err != nil {
		return nil, "", err
	}
	for ref := range refs {
		if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			branches = append(branches, b)
		}
	}
	sort.Strings(branches)
	return branches, strings.TrimPrefix(head, "refs/heads/"), nil
}

func lsRemote(ctx context.Context, client *http.Client, repo, token string) (map[string]string, string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(repo, "/")+"/info/refs?service=git-upload-pack", nil)
	if err != nil {
		return nil, "", err
	}
	if u, p := credentials(token); u != "" {
		req.SetBasicAuth(u, p)
	}
	req.Header.Set("User-Agent", "git/2.45.0 (homeflare)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, "", fmt.Errorf("the repository needs credentials (HTTP %d): add a token", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return nil, "", fmt.Errorf("repository not found (HTTP 404); private repositories need a token")
	case resp.StatusCode != http.StatusOK:
		return nil, "", fmt.Errorf("repository: HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/x-git-upload-pack-advertisement" {
		return nil, "", fmt.Errorf("that URL doesn't look like a git repository (content type %q)", ct)
	}
	return parseAdvertisement(io.LimitReader(resp.Body, 16<<20))
}

// parseAdvertisement reads pkt-lines: "# service=git-upload-pack", a flush,
// then "<sha> <ref>[\0capabilities]" lines until a flush.
func parseAdvertisement(r io.Reader) (map[string]string, string, error) {
	br := bufio.NewReader(r)
	refs := map[string]string{}
	head := ""
	flushes := 0
	for {
		line, flush, err := readPkt(br)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		if flush {
			flushes++
			if flushes == 2 {
				break
			}
			continue
		}
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "#") {
			continue
		}
		line, caps, _ := strings.Cut(line, "\x00")
		for _, c := range strings.Fields(caps) {
			if t, ok := strings.CutPrefix(c, "symref=HEAD:"); ok {
				head = t
			}
		}
		sha, ref, ok := strings.Cut(line, " ")
		if !ok || len(sha) != 40 {
			continue
		}
		if _, err := hex.DecodeString(sha); err != nil {
			continue
		}
		refs[ref] = sha
	}
	return refs, head, nil
}

func readPkt(br *bufio.Reader) (string, bool, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return "", false, err
	}
	n, err := strconv.ParseUint(string(hdr[:]), 16, 16)
	if err != nil {
		return "", false, fmt.Errorf("bad pkt-line length %q", hdr)
	}
	if n == 0 {
		return "", true, nil
	}
	if n < 4 {
		return "", false, fmt.Errorf("bad pkt-line length %d", n)
	}
	buf := make([]byte, n-4)
	if _, err := io.ReadFull(br, buf); err != nil {
		return "", false, err
	}
	return string(buf), false, nil
}
