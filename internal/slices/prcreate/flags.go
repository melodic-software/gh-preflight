package prcreate

import (
	"fmt"
	"strings"
)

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
	Attached           []string
	ForwardArgs        []string
}

type flagKind uint8

const (
	flagKindUnknown flagKind = iota
	flagKindBool
	flagKindValue
)

type flagValueToken struct {
	val      string
	argIdx   int
	attached bool
	prefix   string
}

type flagSpec struct {
	longName   string
	shortName  byte
	kind       flagKind
	applyBool  func(p *ParsedCreateFlags)
	applyValue func(p *ParsedCreateFlags, tok flagValueToken)
}

var ghCreateFlagSpecs = []flagSpec{
	{longName: "--assignee", shortName: 'a', kind: flagKindValue},
	{longName: "--attach", kind: flagKindValue, applyValue: func(p *ParsedCreateFlags, tok flagValueToken) { p.Attached = append(p.Attached, tok.val) }},
	{longName: "--base", shortName: 'B', kind: flagKindValue, applyValue: func(p *ParsedCreateFlags, tok flagValueToken) { p.Base = tok.val }},
	{longName: "--body", shortName: 'b', kind: flagKindValue, applyValue: func(p *ParsedCreateFlags, tok flagValueToken) { p.Body = tok.val; p.BodySet = true }},
	{longName: "--body-file", shortName: 'F', kind: flagKindValue, applyValue: func(p *ParsedCreateFlags, tok flagValueToken) {
		p.BodyFile = tok.val
		p.BodyFileSet = true
		p.BodyFileArgIndex = tok.argIdx
		p.BodyFileAttached = tok.attached
		p.BodyFilePrefix = tok.prefix
	}},
	{longName: "--head", shortName: 'H', kind: flagKindValue},
	{longName: "--label", shortName: 'l', kind: flagKindValue},
	{longName: "--milestone", shortName: 'm', kind: flagKindValue},
	{longName: "--project", shortName: 'p', kind: flagKindValue},
	{longName: "--recover", kind: flagKindValue, applyValue: func(p *ParsedCreateFlags, _ flagValueToken) { p.Recover = true }},
	{longName: "--repo", shortName: 'R', kind: flagKindValue, applyValue: func(p *ParsedCreateFlags, tok flagValueToken) { p.RepoOverride = tok.val }},
	{longName: "--reviewer", shortName: 'r', kind: flagKindValue},
	{longName: "--template", shortName: 'T', kind: flagKindValue},
	{longName: "--title", shortName: 't', kind: flagKindValue, applyValue: func(p *ParsedCreateFlags, tok flagValueToken) { p.Title = tok.val; p.TitleSet = true }},

	{longName: "--draft", shortName: 'd', kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.Draft = true }},
	{longName: "--dry-run", kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.DryRun = true }},
	{longName: "--editor", shortName: 'e', kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.Editor = true }},
	{longName: "--fill", shortName: 'f', kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.Fill = true }},
	{longName: "--fill-first", kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.Fill = true }},
	{longName: "--fill-verbose", kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.Fill = true }},
	{longName: "--help", shortName: 'h', kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.Help = true }},
	{longName: "--no-maintainer-edit", kind: flagKindBool},
	{longName: "--web", shortName: 'w', kind: flagKindBool, applyBool: func(p *ParsedCreateFlags) { p.Web = true }},
}

var (
	longFlagRegistry  map[string]flagSpec
	shortFlagRegistry map[byte]flagSpec
)

func init() {
	longFlagRegistry = make(map[string]flagSpec, len(ghCreateFlagSpecs))
	shortFlagRegistry = make(map[byte]flagSpec, len(ghCreateFlagSpecs))
	for _, spec := range ghCreateFlagSpecs {
		if spec.longName != "" {
			longFlagRegistry[spec.longName] = spec
		}
		if spec.shortName != 0 {
			shortFlagRegistry[spec.shortName] = spec
		}
	}
}

func ParseCreateFlags(args []string) (ParsedCreateFlags, error) {
	parsed := ParsedCreateFlags{
		BodyFileArgIndex: -1,
		ForwardArgs:      make([]string, 0, len(args)),
	}

	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			parsed.ForwardArgs = append(parsed.ForwardArgs, args[i:]...)
			break
		}
		lastConsumed, err := parseCreateArgument(&parsed, args, i)
		if err != nil {
			return ParsedCreateFlags{}, err
		}
		i = lastConsumed
	}

	return parsed, nil
}

func parseCreateArgument(p *ParsedCreateFlags, args []string, idx int) (int, error) {
	consumed, lastConsumed, err := parsePreflightFlag(p, args, idx)
	if err != nil || consumed {
		return lastConsumed, err
	}
	arg := args[idx]
	switch {
	case strings.HasPrefix(arg, "--"):
		return parseLongCreateFlag(p, args, idx)
	case strings.HasPrefix(arg, "-") && len(arg) > 1:
		return parseShortCreateFlags(p, args, idx)
	default:
		p.ForwardArgs = append(p.ForwardArgs, arg)
		return idx, nil
	}
}

func parsePreflightFlag(p *ParsedCreateFlags, args []string, idx int) (bool, int, error) {
	arg := args[idx]
	switch {
	case arg == "--trust-repo-providers":
		p.TrustRepoProviders = true
		return true, idx, nil
	case arg == "--scaffold":
		p.Scaffold = true
		return true, idx, nil
	case arg == "--repo-dir":
		if idx+1 >= len(args) {
			return false, idx, fmt.Errorf("flag --repo-dir requires a value")
		}
		p.RepoDir = args[idx+1]
		p.RepoDirSet = true
		return true, idx + 1, nil
	case strings.HasPrefix(arg, "--repo-dir="):
		p.RepoDir = strings.TrimPrefix(arg, "--repo-dir=")
		p.RepoDirSet = true
		return true, idx, nil
	case arg == "-C":
		if idx+1 >= len(args) {
			return false, idx, fmt.Errorf("flag -C requires a value")
		}
		p.ChDir = args[idx+1]
		p.ChDirSet = true
		return true, idx + 1, nil
	case strings.HasPrefix(arg, "-C="):
		p.ChDir = strings.TrimPrefix(arg, "-C=")
		p.ChDirSet = true
		return true, idx, nil
	case strings.HasPrefix(arg, "-C") && len(arg) > 2:
		p.ChDir = arg[2:]
		p.ChDirSet = true
		return true, idx, nil
	default:
		return false, idx, nil
	}
}

func parseLongCreateFlag(p *ParsedCreateFlags, args []string, idx int) (int, error) {
	arg := args[idx]
	name, val, hasEq := strings.Cut(arg, "=")
	spec, ok := longFlagRegistry[name]
	if !ok {
		p.ForwardArgs = append(p.ForwardArgs, arg)
		return idx, nil
	}
	if spec.kind == flagKindBool {
		p.ForwardArgs = append(p.ForwardArgs, arg)
		if (!hasEq || (val != "false" && val != "0")) && spec.applyBool != nil {
			spec.applyBool(p)
		}
		return idx, nil
	}
	if hasEq {
		argIdx := len(p.ForwardArgs)
		p.ForwardArgs = append(p.ForwardArgs, arg)
		if spec.applyValue != nil {
			spec.applyValue(p, flagValueToken{val: val, argIdx: argIdx, attached: true, prefix: name + "="})
		}
		return idx, nil
	}
	if idx+1 >= len(args) {
		return idx, fmt.Errorf("flag %s requires a value", name)
	}
	val = args[idx+1]
	p.ForwardArgs = append(p.ForwardArgs, arg)
	valIdx := len(p.ForwardArgs)
	p.ForwardArgs = append(p.ForwardArgs, val)
	if spec.applyValue != nil {
		spec.applyValue(p, flagValueToken{val: val, argIdx: valIdx})
	}
	return idx + 1, nil
}

func parseShortCreateFlags(p *ParsedCreateFlags, args []string, idx int) (int, error) {
	cluster := args[idx][1:]
	for i := range len(cluster) {
		spec, ok := shortFlagRegistry[cluster[i]]
		if !ok {
			break
		}
		if spec.kind != flagKindBool {
			return parseShortFlagValue(p, args, idx, i+1, spec)
		}
		if spec.applyBool != nil {
			spec.applyBool(p)
		}
	}
	p.ForwardArgs = append(p.ForwardArgs, args[idx])
	return idx, nil
}

func parseShortFlagValue(p *ParsedCreateFlags, args []string, idx, flagPos int, spec flagSpec) (int, error) {
	arg := args[idx]
	flags, attached := arg[:flagPos+1], arg[flagPos+1:]
	token := flagValueToken{val: attached, argIdx: len(p.ForwardArgs), attached: true, prefix: flags}
	forwarded := args[idx : idx+1]
	if attached == "" {
		if idx+1 >= len(args) {
			return idx, fmt.Errorf("flag -%c requires a value", arg[flagPos])
		}
		token = flagValueToken{val: args[idx+1], argIdx: len(p.ForwardArgs) + 1}
		forwarded = args[idx : idx+2]
	}
	p.ForwardArgs = append(p.ForwardArgs, forwarded...)
	if spec.applyValue != nil {
		spec.applyValue(p, token)
	}
	return idx + len(forwarded) - 1, nil
}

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
