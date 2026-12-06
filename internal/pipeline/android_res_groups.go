package pipeline

import (
	"strings"

	"github.com/kaeawc/krit/internal/android"
)

// resDirGroupIndex is one run's android.ResDirGroups of the project's res directories (#2186), computed once: each
// call reads build scripts and globs source sets, and the resource phase (which dirs it scans), its cache keys and the
// code-reference roots all ask for it. RunProjectStreaming resets it, so a second run in one process regroups.
type resDirGroupIndex struct {
	groups []android.ResDirGroup
	// groupOf maps every directory of every group to its index in groups.
	groupOf map[string]int
	// dirs are the directories of every group, in group order.
	dirs []string
}

// resDirGroupsMemo shares the groups between the keys and phases of one run.
var resDirGroupsMemo runScoped[*resDirGroupIndex]

// resDirGroupsOf returns the run's groups of resDirs.
func resDirGroupsOf(resDirs []string) *resDirGroupIndex {
	return resDirGroupsMemo.get(strings.Join(resDirs, "\x00"), func() *resDirGroupIndex {
		idx := &resDirGroupIndex{groups: android.ResDirGroups(resDirs), groupOf: map[string]int{}}
		for i, g := range idx.groups {
			for _, dir := range g.Dirs {
				idx.groupOf[dir] = i
				idx.dirs = append(idx.dirs, dir)
			}
		}
		return idx
	})
}

// membersOf returns the directories checked together with dir: its group's, or android.ModuleResDirs for a directory
// in no group.
func (idx *resDirGroupIndex) membersOf(dir string) []string {
	if idx != nil {
		if i, ok := idx.groupOf[dir]; ok {
			return idx.groups[i].Dirs
		}
	}
	return android.ModuleResDirs(dir)
}
