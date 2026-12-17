package deploy

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// SourceFile is one file of a build, as the Dashboard's editor sees it.
type SourceFile struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Text    bool   `json:"text"`
	Content string `json:"content,omitempty"` // text files up to maxEditable
}

// FileChange replaces or adds a file; a nil change deletes it.
type FileChange struct {
	Content  string `json:"content"`
	Encoding string `json:"encoding,omitempty"` // "" or "utf8", or "base64"
}

const maxEditable = 1 << 20

// skipped are folders the editor doesn't show or keep.
func skipped(rel string) bool {
	return rel == "node_modules" || strings.HasPrefix(rel, "node_modules/") || rel == ".git" || strings.HasPrefix(rel, ".git/") ||
		rel == ".wrangler" || strings.HasPrefix(rel, ".wrangler/")
}

// Source lists the files of the app's current build.
func (s *Service) Source(app string) (store.Deployment, []SourceFile, error) {
	dep, dir, err := s.currentBuildDir(app)
	if err != nil {
		return dep, nil, err
	}
	defer os.RemoveAll(dir)
	files := []SourceFile{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && skipped(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		f := SourceFile{Path: rel, Size: fi.Size()}
		if fi.Size() <= maxEditable {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if utf8.Valid(b) && !strings.ContainsRune(string(b), 0) {
				f.Text, f.Content = true, string(b)
			}
		}
		files = append(files, f)
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return dep, files, err
}

func (s *Service) currentBuildDir(app string) (store.Deployment, string, error) {
	var dep store.Deployment
	found := false
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			dep, found = a.Current()
		}
	})
	if !found {
		return dep, "", UserError{fmt.Errorf("%q has no deployment yet", app)}
	}
	dir, err := os.MkdirTemp("", "homeflare-src-*")
	if err != nil {
		return dep, "", err
	}
	path, err := s.buildPath(app, dep.Build)
	if err != nil {
		os.RemoveAll(dir)
		return dep, "", err
	}
	f, err := os.Open(path)
	if err != nil {
		os.RemoveAll(dir)
		return dep, "", err
	}
	defer f.Close()
	if err := extractTarGz(f, dir); err != nil {
		os.RemoveAll(dir)
		return dep, "", err
	}
	return dep, dir, nil
}

// cleanSourcePath accepts a relative path inside the project.
func cleanSourcePath(p string) (string, error) {
	c := path.Clean("/" + strings.ReplaceAll(p, "\\", "/"))[1:]
	if c == "" || c == "." || strings.HasPrefix(c, "../") || c != strings.TrimPrefix(p, "./") && c != p {
		return "", fmt.Errorf("bad file path %q", p)
	}
	if skipped(c) {
		return "", fmt.Errorf("%q is in a folder Homeflare doesn't keep", p)
	}
	return c, nil
}

// DeployFiles applies changes to the current build (or to an empty project
// when fresh) and deploys the result as a new build. source labels the
// deployment ("editor", "dashboard").
func (s *Service) DeployFiles(ctx context.Context, app string, fresh bool, changes map[string]*FileChange, source string) (Result, error) {
	if err := ValidApp(app); err != nil {
		return Result{}, UserError{err}
	}
	if len(changes) == 0 {
		return Result{}, UserError{errors.New("no files to deploy")}
	}
	var dir, env string
	if fresh {
		var err error
		if dir, err = os.MkdirTemp("", "homeflare-src-*"); err != nil {
			return Result{}, err
		}
	} else {
		dep, d, err := s.currentBuildDir(app)
		if err != nil {
			return Result{}, err
		}
		dir, env = d, dep.Env
	}
	defer os.RemoveAll(dir)
	var total int64
	for p, ch := range changes {
		rel, err := cleanSourcePath(p)
		if err != nil {
			return Result{}, UserError{err}
		}
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if ch == nil {
			if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
				return Result{}, err
			}
			continue
		}
		b := []byte(ch.Content)
		if ch.Encoding == "base64" {
			if b, err = base64.StdEncoding.DecodeString(ch.Content); err != nil {
				return Result{}, UserError{fmt.Errorf("%s: %w", rel, err)}
			}
		}
		if total += int64(len(b)); total > MaxUpload {
			return Result{}, UserError{fmt.Errorf("files are larger than %d MB", MaxUpload>>20)}
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return Result{}, err
		}
		if err := os.WriteFile(full, b, 0o644); err != nil {
			return Result{}, err
		}
	}

	unlock := s.lock(app)
	defer unlock()
	build := auth.NewID()
	path, err := s.buildPath(app, build)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Result{}, err
	}
	if err := writeTarGz(dir, path); err != nil {
		return Result{}, err
	}
	res, err := s.run(ctx, app, build, env, source)
	if err != nil {
		os.Remove(path)
	}
	return res, err
}
