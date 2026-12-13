package setup

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The first screen's look at how wide a folder is (the simple wizard,
// prototypes/onboarding-s1-simple.html): a folder that holds several
// projects is not offered as it is, the home folder and the disk are
// refused, and folders macOS guards ask the owner once.

// tooBroad reports whether path is the home folder, a folder above it or
// the disk: the AI would reach everything of the owner's.
func tooBroad(path, home string) bool {
	p := filepath.Clean(path)
	if p == "/" || p == "/Users" || p == "/Volumes" {
		return true
	}
	if home == "" {
		return false
	}
	h := filepath.Clean(home)
	return p == h || strings.HasPrefix(h, p+string(filepath.Separator))
}

// protectedDirs are the folders under the home folder macOS asks about
// before an app reads them (Files and Folders).
var protectedDirs = []string{"Desktop", "Documents", "Downloads"}

// guarded reports whether path is in one of protectedDirs.
func guarded(path, home string) bool {
	if home == "" {
		return false
	}
	for _, d := range protectedDirs {
		root := filepath.Join(home, d)
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// maxProjects bounds the child projects offered for a folder of projects.
const maxProjects = 8

// childProjects lists the projects directly inside dir: git repositories
// first (a .git entry), then other folders, newest first within each;
// hidden folders are left out. It returns nil unless at least two are git
// repositories: only then is dir a folder of projects rather than a
// project.
func childProjects(dir string) []Recent {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type cand struct {
		r   Recent
		git bool
	}
	var cs []cand
	gits := 0
	for _, e := range ents {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		p := filepath.Join(dir, name)
		c := cand{r: Recent{Path: p, Name: name, Source: "child"}}
		if fi, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			c.git = true
			c.r.Source = "child_git"
			gits++
			c.r.At = fi.ModTime().UnixMilli()
		} else if fi, err := os.Stat(p); err == nil {
			c.r.At = fi.ModTime().UnixMilli()
		}
		cs = append(cs, c)
	}
	if gits < 2 {
		return nil
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].git != cs[j].git {
			return cs[i].git
		}
		return cs[i].r.At > cs[j].r.At
	})
	var out []Recent
	for _, c := range cs {
		if len(out) == maxProjects {
			break
		}
		out = append(out, c.r)
	}
	return out
}
