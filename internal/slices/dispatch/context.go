package dispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	MaxContextRepos    = 5
	MaxPrefetchURLs    = 10
	MaxInstructionsLen = 4000
	MaxPrefetchURLsLen = 4096
)

var (
	validContextRepoSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}/[A-Za-z0-9._-]{1,100}$`)
)

func validateInstructionsLength(instructions string) error {
	if n := utf8.RuneCountInString(instructions); n > MaxInstructionsLen {
		return fmt.Errorf(
			"instructions exceed maximum length of %d characters (got %d); shorten the prompt or attach larger context via --issue-artifact",
			MaxInstructionsLen,
			n,
		)
	}
	return nil
}

type limitedList struct {
	flag  string
	limit int
	seen  map[string]bool
	items []string
}

func (l *limitedList) add(key, item string) error {
	if l.seen[key] {
		return nil
	}
	l.seen[key] = true
	l.items = append(l.items, item)
	if len(l.items) > l.limit {
		return fmt.Errorf("too many %s entries (%d): maximum is %d", l.flag, len(l.items), l.limit)
	}
	return nil
}

func normalizeContextRepos(rawItems []string, targetRepo string) ([]string, error) {
	_, targetOwner, targetName, _ := domain.SplitHostOwnerRepo(targetRepo)
	repos := limitedList{
		flag:  "--context-repo",
		limit: MaxContextRepos,
		seen:  map[string]bool{strings.ToLower(targetOwner + "/" + targetName): true},
	}
	for _, raw := range rawItems {
		parts, err := splitListEntry(raw, repos.flag)
		if err != nil {
			return nil, err
		}
		for _, part := range parts {
			if err := validateContextRepo(part, targetOwner); err != nil {
				return nil, err
			}
			if err := repos.add(strings.ToLower(part), part); err != nil {
				return nil, err
			}
		}
	}
	return repos.items, nil
}

func validateContextRepo(slug, targetOwner string) error {
	owner, name, _ := strings.Cut(slug, "/")
	if !validContextRepoSlugPattern.MatchString(slug) || strings.Contains(slug, "..") || name == "." {
		return fmt.Errorf("invalid --context-repo %q (expected owner/repo without path traversal)", slug)
	}
	if targetOwner != "" && !strings.EqualFold(owner, targetOwner) {
		return fmt.Errorf("context repository %q must belong to target owner %q", slug, targetOwner)
	}
	return nil
}

func containsASCIIControlOrSpace(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func normalizePrefetchURLs(rawItems []string) ([]string, error) {
	urls := limitedList{flag: "--prefetch-url", limit: MaxPrefetchURLs, seen: map[string]bool{}}
	for _, raw := range rawItems {
		if strings.ContainsRune(raw, '\x00') {
			return nil, fmt.Errorf("invalid --prefetch-url %q: must not contain control characters", raw)
		}
		parts, err := splitPrefetchEntries(raw)
		if err != nil {
			return nil, err
		}
		for _, part := range parts {
			normalized, err := normalizePrefetchURL(part)
			if err != nil {
				return nil, err
			}
			if err := urls.add(normalized, normalized); err != nil {
				return nil, err
			}
		}
	}
	if length := utf8.RuneCountInString(strings.Join(urls.items, "\n")); length > MaxPrefetchURLsLen {
		return nil, fmt.Errorf("serialized prefetch URLs exceed maximum length of %d characters (got %d)", MaxPrefetchURLsLen, length)
	}
	return urls.items, nil
}

func normalizePrefetchURL(trimmed string) (string, error) {
	if containsASCIIControlOrSpace(trimmed) {
		return "", fmt.Errorf("invalid --prefetch-url %q: must not contain control characters or whitespace", trimmed)
	}
	if strings.Contains(trimmed, ",") {
		return "", fmt.Errorf("invalid --prefetch-url %q: pass one HTTPS URL per --prefetch-url flag (commas are not allowed)", trimmed)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Hostname() == "" || parsed.Opaque != "" {
		return "", fmt.Errorf("invalid --prefetch-url %q: expected an HTTPS URL", trimmed)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("invalid --prefetch-url %q: only https: URLs are permitted", trimmed)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("invalid --prefetch-url %q: embedded credentials are not permitted", trimmed)
	}
	return parsed.String(), nil
}

func decodeJSONStringArray(raw string, label string) ([]string, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false, nil
	}
	var items []string
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return nil, true, fmt.Errorf("invalid %s JSON array: %w", label, err)
	}
	return items, true, nil
}

func splitListEntry(raw string, label string) ([]string, error) {
	items, isJSON, err := decodeJSONStringArray(raw, label)
	if !isJSON {
		items = strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == ',' })
	}
	return trimmedNonEmpty(items), err
}

func trimmedNonEmpty(items []string) []string {
	var out []string
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func splitPrefetchEntries(raw string) ([]string, error) {
	items, isJSON, err := decodeJSONStringArray(raw, "--prefetch-url")
	if !isJSON {
		items = strings.Split(raw, "\n")
	}
	return trimmedNonEmpty(items), err
}

func isVisibilityCompatible(targetMeta domain.RepositoryMetadata, siblingMeta domain.RepositoryMetadata) bool {
	caller := normalizedVisibility(targetMeta)
	sibling := normalizedVisibility(siblingMeta)
	siblingIsPublic := !siblingMeta.Private && sibling == "public"
	switch caller {
	case "private":
		return true
	case "internal":
		return siblingIsPublic || sibling == "internal"
	case "public":
		return siblingIsPublic
	default:
		return false
	}
}

func normalizedVisibility(meta domain.RepositoryMetadata) string {
	vis := strings.ToLower(strings.TrimSpace(meta.Visibility))
	if vis != "" {
		return vis
	}
	if meta.Private {
		return "private"
	}
	return ""
}

type contextRepoResolution struct {
	Repos []string
	IDs   []string
	Emit  bool
}

func resolveContextRepoMetadata(
	ctx context.Context,
	targetRepo string,
	repos []string,
	reader domain.RepositoryMetadataReader,
) (contextRepoResolution, error) {
	if len(repos) == 0 {
		return contextRepoResolution{}, nil
	}
	if strings.TrimSpace(targetRepo) == "" {
		return contextRepoResolution{}, fmt.Errorf("--context-repo requires a resolved target repository (pass -R owner/repo or run inside a git checkout with origin)")
	}
	if reader == nil {
		return contextRepoResolution{}, fmt.Errorf("cannot resolve --context-repo metadata: repository metadata reader is not configured")
	}

	targetMeta, err := reader.GetRepositoryMetadata(ctx, targetRepo)
	if err != nil {
		return contextRepoResolution{}, fmt.Errorf("query target repository %q visibility: %w", targetRepo, err)
	}
	targetVis, err := knownVisibility("target", targetRepo, targetMeta)
	if err != nil {
		return contextRepoResolution{}, err
	}

	hostPrefix := ""
	if targetHost, _, _, _ := domain.SplitHostOwnerRepo(targetRepo); targetHost != "" {
		hostPrefix = targetHost + "/"
	}
	ids := make([]string, 0, len(repos))
	for _, repo := range repos {
		meta, err := reader.GetRepositoryMetadata(ctx, hostPrefix+repo)
		if err != nil {
			return contextRepoResolution{}, fmt.Errorf("query context repository %q metadata: %w", repo, err)
		}
		visibility, err := knownVisibility("context", repo, meta)
		if err != nil {
			return contextRepoResolution{}, err
		}
		if !isVisibilityCompatible(targetMeta, meta) {
			return contextRepoResolution{}, fmt.Errorf(
				"refusing to attach %s context repository %q to %s target repository %q: public callers may only reference public context repos; internal callers may only reference public or internal context repos",
				visibility, repo, targetVis, targetRepo,
			)
		}
		ids = append(ids, strconv.FormatInt(meta.ID, 10))
	}

	return contextRepoResolution{
		Repos: repos,
		IDs:   ids,
		Emit:  targetVis == "private" || targetVis == "internal",
	}, nil
}

func knownVisibility(role, repo string, meta domain.RepositoryMetadata) (string, error) {
	if meta.ID <= 0 {
		return "", fmt.Errorf("%s repository %q returned invalid numeric id %d", role, repo, meta.ID)
	}
	visibility := normalizedVisibility(meta)
	if visibility == "" {
		return "", fmt.Errorf("%s repository %q returned unknown visibility (failing closed)", role, repo)
	}
	return visibility, nil
}
