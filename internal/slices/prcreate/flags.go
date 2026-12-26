package prcreate

import (
	"fmt"
	"strings"
)

// ParsedCreateFlags captures the flags parsed from a `gh pr create` invocation
// alongside the exact argument list to forward to `gh pr create`.
type ParsedCreateFlags struct {
	Title              string
	TitleSet           bool
	Body               string
	BodySet            bool
	BodyFile           string
	BodyFileSet        bool
	BodyFileArgIndex   int
	BodyFileAttached   bool
	BodyFilePrefix     string
	Base               string
	RepoOverride       string
	RepoDir            string
	RepoDirSet         bool
	ChDir              string
	ChDirSet           bool
	Draft              bool
	DryRun             bool
	Fill               bool
	Web                bool
	Editor             bool
	Recover            bool
	Help               bool
	Scaffold           bool
	TrustRepoProviders bool
	ForwardArgs        []string
}

var valueLongFlags = map[string]bool{
	"--assignee":  true,
	"--base":      true,
	"--body":      true,
	"--body-file": true,
	"--head":      true,
	"--label":     true,
	"--milestone": true,
	"--project":   true,
	"--recover":   true,
	"--repo":      true,
	"--reviewer":  true,
	"--template":  true,
	"--title":     true,
}

var boolLongFlags = map[string]bool{
	"--draft":              true,
	"--dry-run":            true,
	"--editor":             true,
	"--fill":               true,
	"--fill-first":         true,
	"--fill-verbose":       true,
	"--help":               true,
	"--no-maintainer-edit": true,
	"--web":                true,
}

var valueShortFlags = map[byte]bool{
	'a': true,
	'B': true,
	'b': true,
	'F': true,
	'H': true,
	'l': true,
	'm': true,
	'p': true,
	'R': true,
	'r': true,
	'T': true,
	't': true,
}

var boolShortFlags = map[byte]bool{
	'd': true,
	'e': true,
	'f': true,
	'h': true,
	'w': true,
}

// ParseCreateFlags parses `gh pr create` flags natively without losing any
// flag ordering or unknown passthrough flags.
func ParseCreateFlags(args []string) (ParsedCreateFlags, error) {
	parsed := ParsedCreateFlags{
		BodyFileArgIndex: -1,
		ForwardArgs:      make([]string, 0, len(args)),
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]

		if arg == "--" {
			parsed.ForwardArgs = append(parsed.ForwardArgs, args[i:]...)
			break
		}

		if arg == "--trust-repo-providers" {
			parsed.TrustRepoProviders = true
			continue
		}

		if arg == "--scaffold" {
			parsed.Scaffold = true
			continue
		}

		if arg == "--repo-dir" {
			if i+1 >= len(args) {
				return ParsedCreateFlags{}, fmt.Errorf("flag --repo-dir requires a value")
			}
			i++
			parsed.RepoDir = args[i]
			parsed.RepoDirSet = true
			continue
		}
		if val, ok := strings.CutPrefix(arg, "--repo-dir="); ok {
			parsed.RepoDir = val
			parsed.RepoDirSet = true
			continue
		}

		if arg == "-C" {
			if i+1 >= len(args) {
				return ParsedCreateFlags{}, fmt.Errorf("flag -C requires a value")
			}
			i++
			parsed.ChDir = args[i]
			parsed.ChDirSet = true
			continue
		}
		if val, ok := strings.CutPrefix(arg, "-C="); ok {
			parsed.ChDir = val
			parsed.ChDirSet = true
			continue
		}
		if strings.HasPrefix(arg, "-C") && len(arg) > 2 {
			parsed.ChDir = arg[2:]
			parsed.ChDirSet = true
			continue
		}

		if strings.HasPrefix(arg, "--") {
			name, val, hasEq := strings.Cut(arg, "=")
			if boolLongFlags[name] {
				parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
				if hasEq {
					if val == "false" || val == "0" {
						continue
					}
				}
				applyLongBool(&parsed, name)
				continue
			}
			if valueLongFlags[name] {
				if hasEq {
					idx := len(parsed.ForwardArgs)
					parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
					applyLongValue(&parsed, name, flagValueToken{val: val, argIdx: idx, attached: true, prefix: name + "="})
					continue
				}
				if i+1 >= len(args) {
					return ParsedCreateFlags{}, fmt.Errorf("flag %s requires a value", name)
				}
				i++
				val = args[i]
				parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
				valIdx := len(parsed.ForwardArgs)
				parsed.ForwardArgs = append(parsed.ForwardArgs, val)
				applyLongValue(&parsed, name, flagValueToken{val: val, argIdx: valIdx})
				continue
			}
			// Unknown long flag: forward untouched.
			parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
			continue
		}

		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			cluster := arg[1:]
			handled := false
			for ci := 0; ci < len(cluster); ci++ {
				ch := cluster[ci]
				if boolShortFlags[ch] {
					applyShortBool(&parsed, ch)
					handled = true
					continue
				}
				if valueShortFlags[ch] {
					handled = true
					rest := cluster[ci+1:]
					if rest != "" {
						idx := len(parsed.ForwardArgs)
						parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
						prefix := "-" + cluster[:ci+1]
						applyShortValue(&parsed, ch, flagValueToken{val: rest, argIdx: idx, attached: true, prefix: prefix})
					} else {
						if i+1 >= len(args) {
							return ParsedCreateFlags{}, fmt.Errorf("flag -%c requires a value", ch)
						}
						i++
						val := args[i]
						parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
						valIdx := len(parsed.ForwardArgs)
						parsed.ForwardArgs = append(parsed.ForwardArgs, val)
						applyShortValue(&parsed, ch, flagValueToken{val: val, argIdx: valIdx})
					}
					goto nextArg
				}
				// Unknown short flag: forward as-is.
				break
			}
			if handled {
				parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
				continue
			}
			parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
			continue
		}

		parsed.ForwardArgs = append(parsed.ForwardArgs, arg)
	nextArg:
	}

	return parsed, nil
}

func applyLongBool(p *ParsedCreateFlags, name string) {
	switch name {
	case "--draft":
		p.Draft = true
	case "--dry-run":
		p.DryRun = true
	case "--fill", "--fill-first", "--fill-verbose":
		p.Fill = true
	case "--web":
		p.Web = true
	case "--editor":
		p.Editor = true
	case "--help":
		p.Help = true
	}
}

func applyShortBool(p *ParsedCreateFlags, ch byte) {
	switch ch {
	case 'd':
		p.Draft = true
	case 'e':
		p.Editor = true
	case 'f':
		p.Fill = true
	case 'w':
		p.Web = true
	case 'h':
		p.Help = true
	}
}

type flagValueToken struct {
	val      string
	argIdx   int
	attached bool
	prefix   string
}

func applyLongValue(p *ParsedCreateFlags, name string, tok flagValueToken) {
	switch name {
	case "--title":
		p.Title = tok.val
		p.TitleSet = true
	case "--body":
		p.Body = tok.val
		p.BodySet = true
	case "--body-file":
		p.BodyFile = tok.val
		p.BodyFileSet = true
		p.BodyFileArgIndex = tok.argIdx
		p.BodyFileAttached = tok.attached
		p.BodyFilePrefix = tok.prefix
	case "--base":
		p.Base = tok.val
	case "--repo":
		p.RepoOverride = tok.val
	case "--recover":
		p.Recover = true
	}
}

func applyShortValue(p *ParsedCreateFlags, ch byte, tok flagValueToken) {
	switch ch {
	case 't':
		p.Title = tok.val
		p.TitleSet = true
	case 'b':
		p.Body = tok.val
		p.BodySet = true
	case 'F':
		p.BodyFile = tok.val
		p.BodyFileSet = true
		p.BodyFileArgIndex = tok.argIdx
		p.BodyFileAttached = tok.attached
		p.BodyFilePrefix = tok.prefix
	case 'B':
		p.Base = tok.val
	case 'R':
		p.RepoOverride = tok.val
	}
}

// RewriteBodyFile replaces the body-file argument in ForwardArgs with newPath.
func (p *ParsedCreateFlags) RewriteBodyFile(newPath string) {
	if p.BodyFileArgIndex < 0 || p.BodyFileArgIndex >= len(p.ForwardArgs) {
		return
	}
	if p.BodyFileAttached {
		p.ForwardArgs[p.BodyFileArgIndex] = p.BodyFilePrefix + newPath
		return
	}
	p.ForwardArgs[p.BodyFileArgIndex] = newPath
}
