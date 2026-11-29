package scan

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/trackedfiles"
)

// --diff and --delta compare the working tree with a ref, so a file git
// neither tracks nor ignores is new since the ref (#1958). Listing them walks
// the worktree: on a 116k-file checkout with 60k ignored build outputs, 0.55 s
// warm for the whole repository, 70 ms for one module (#2098 review). The
// scan's file walk already lists each scan root's untracked files in the
// run's trackedfiles index, so these read that listing instead of running git
// again.

// untrackedFiles returns the absolute paths of untracked, unignored files
// under the scan paths.
type untrackedFiles func() ([]string, error)

// untrackedRepoFiles returns all of the repository's untracked, unignored
// files, repository-relative as `git diff --name-only` prints names.
type untrackedRepoFiles func() ([]string, error)

// gitUntrackedUnder lists the untracked files under scanPaths with git on
// each call, from the working directory's repository.
func gitUntrackedUnder(scanPaths []string) untrackedFiles {
	return func() ([]string, error) {
		names, err := pipeline.GitUntrackedFiles("", scanPaths)
		if err != nil {
			return nil, err
		}
		resolve := gitRootResolver()
		abs := make([]string, 0, len(names))
		for _, name := range names {
			if p := resolve(name); p != "" {
				abs = append(abs, p)
			}
		}
		return abs, nil
	}
}

// gitUntrackedRepo lists the repository at repoRoot's untracked files with
// git on each call.
func gitUntrackedRepo(repoRoot string) untrackedRepoFiles {
	return func() ([]string, error) { return pipeline.GitUntrackedFiles(repoRoot, nil) }
}

// runUntracked memoizes a run's untracked listings.
type runUntracked struct {
	scanOnce sync.Once
	scan     []string
	scanErr  error
	repoOnce sync.Once
	repo     []string
	repoErr  error
}

// untrackedUnderScanPaths is the runner's untrackedFiles: each scan
// directory's listing comes from r.trackedFiles, which the file walk already
// filled, so it adds no git call; a scan path naming a file is listed with
// an exact pathspec.
func (r *runner) untrackedUnderScanPaths() ([]string, error) {
	r.untracked.scanOnce.Do(func() {
		var files []string
		for _, root := range r.paths {
			abs, err := filepath.Abs(root)
			if err != nil {
				continue
			}
			if info, err := os.Stat(abs); err == nil && !info.IsDir() {
				listed, err := gitUntrackedUnder([]string{abs})()
				if err != nil {
					r.untracked.scanErr = err
					return
				}
				files = append(files, listed...)
				continue
			}
			names, err := r.untrackedIn(abs)
			if err != nil {
				r.untracked.scanErr = err
				return
			}
			for _, name := range names {
				files = append(files, filepath.Join(abs, filepath.FromSlash(name)))
			}
		}
		r.untracked.scan = files
	})
	return r.untracked.scan, r.untracked.scanErr
}

// untrackedInRepo is the runner's untrackedRepoFiles: the repository root's
// listing, shared with the file walk when it scans the root, listed at most
// once per run otherwise.
func (r *runner) untrackedInRepo() ([]string, error) {
	r.untracked.repoOnce.Do(func() {
		top := gitRootResolver()(".")
		r.untracked.repo, r.untracked.repoErr = r.untrackedIn(top)
	})
	return r.untracked.repo, r.untracked.repoErr
}

// untrackedIn lists dir's untracked files relative to dir, through the run's
// index when it has one. A failed listing is an error, so the --diff filter
// shows every finding instead of dropping those in new files.
func (r *runner) untrackedIn(dir string) ([]string, error) {
	if idx, ok := r.trackedFiles.(trackedfiles.UntrackedIndex); ok {
		if names, ok, err := idx.Untracked(dir); ok {
			return names, err
		}
	}
	return trackedfiles.GitUntrackedFiles(dir)
}
