package resume

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func DetectProject(start string) (Project, error) {
	abs, err := filepath.Abs(start)
	if err != nil {
		return Project{}, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return Project{}, err
	}

	root := gitRoot(abs)
	if root == "" {
		root = abs
	}

	return Project{Path: abs, Root: cleanPath(root)}, nil
}

func gitRoot(dir string) string {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" {
		return gitRootExec(dir)
	}
	cur := filepath.Clean(dir)
	// Inside a .git directory itself: git rev-parse --show-toplevel fails.
	for _, part := range strings.Split(filepath.ToSlash(cur), "/") {
		if part == ".git" {
			return ""
		}
	}
	for {
		dotGit := filepath.Join(cur, ".git")
		if info, err := os.Stat(dotGit); err == nil {
			if info.IsDir() || isGitDirFile(dotGit) {
				return cleanPath(cur)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func isGitDirFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [7]byte
	n, _ := f.Read(buf[:])
	return string(buf[:n]) == "gitdir:"
}

func gitRootExec(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return cleanPath(strings.TrimSpace(string(out)))
}

func cleanPath(path string) string {
	if path == "" {
		return ""
	}
	path = ExpandHome(path)
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	eval, err := filepath.EvalSymlinks(path)
	if err == nil {
		path = eval
	}
	return filepath.Clean(path)
}

// ExpandHome rewrites a leading "~" or "~/" to the user's home directory; the
// path is returned unchanged when the home directory is unknown.
func ExpandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path[1:], "/"))
}

func PathMatches(project Project, candidate string) bool {
	candidate = cleanPath(candidate)
	if candidate == "" {
		return false
	}
	root := cleanPath(project.Root)
	if samePathOrChildClean(root, candidate) {
		return true
	}
	if project.Path == "" || project.Path == project.Root {
		return false
	}
	return samePathOrChildClean(cleanPath(project.Path), candidate)
}

func samePathOrChildClean(parent, child string) bool {
	if parent == "" || child == "" {
		return false
	}
	if child == parent {
		return true
	}
	if parent == string(filepath.Separator) {
		return strings.HasPrefix(child, parent)
	}
	return len(child) > len(parent) &&
		strings.HasPrefix(child, parent) &&
		child[len(parent)] == filepath.Separator
}
