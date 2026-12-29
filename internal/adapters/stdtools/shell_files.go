package stdtools

import (
	"bufio"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const shellFirstLineLimit = 256

var (
	shellGlobs     = []string{"**/*.{sh,bash}"}
	shellShebangRe = regexp.MustCompile(
		`^#![ \t]*/([^\s=]*/)?` +
			`(env[ \t]+(((-u|--unset|-C|--chdir)[ \t]+\S+|-\S+|[^\s=]+=\S*)[ \t]+|(-[[:alpha:]]*S|--split-string=))*([^\s=]*/)?)?` +
			`(sh|bash|dash)(\s|$)`)
	shellDirectiveRe = regexp.MustCompile(`^#[ \t]*shellcheck[ \t]([^#]*[ \t])?shell=(sh|bash|dash)(\s|$)`)
)

func matchShellFiles(repoRoot string, files []string) []string {
	matched := domain.MatchGlobs(files, shellGlobs)
	for _, file := range files {
		if !strings.Contains(path.Base(filepath.ToSlash(file)), ".") && startsLikeShell(repoRoot, file) {
			matched = append(matched, filepath.ToSlash(file))
		}
	}
	return matched
}

func startsLikeShell(repoRoot string, file string) bool {
	name := filepath.Join(repoRoot, filepath.FromSlash(file))
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	handle, err := os.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = handle.Close() }()
	line, err := bufio.NewReader(io.LimitReader(handle, shellFirstLineLimit)).ReadString('\n')
	if err != nil && err != io.EOF {
		return false
	}
	return shellShebangRe.MatchString(line) || shellDirectiveRe.MatchString(line)
}
