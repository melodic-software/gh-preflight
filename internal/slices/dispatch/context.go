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

// Shared dispatch input contract limits aligned with ci-workflows SSOT.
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

func normalizeContextRepos(rawItems []string, targetRepo string) ([]string, error) {
	if len(rawItems) == 0 {
		return nil, nil
	}
	_, targetOwner, targetName, targetOK := domain.SplitHostOwnerRepo(targetRepo)
	targetKey := ""
	if targetOK {
		targetKey = strings.ToLower(targetOwner + "/" + targetName)
	}

	seen := make(map[string]bool)
	out := make([]string, 0, len(rawItems))
	for _, raw := range rawItems {
		parts, err := splitListEntry(raw, "--context-repo")
		if err != nil {
			return nil, err
		}
		for _, part := range parts {
			if part == "" {
				continue
			}
			if !validContextRepoSlugPattern.MatchString(part) || strings.Contains(part, "..") {
				return nil, fmt.Errorf("invalid --context-repo %q (expected owner/repo without path traversal)", part)
			}
			owner, repoName, _ := strings.Cut(part, "/")
			if repoName == "." {
				return nil, fmt.Errorf("invalid --context-repo %q (expected owner/repo without path traversal)", part)
			}
			if targetOwner != "" && !strings.EqualFold(owner, targetOwner) {
				return nil, fmt.Errorf("context repository %q must belong to target owner %q", part, targetOwner)
			}
			key := strings.ToLower(part)
			if key == targetKey || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, part)
			if len(out) > MaxContextRepos {
				return nil, fmt.Errorf("too many --context-repo entries (%d): maximum is %d", len(out), MaxContextRepos)
			}
		}
	}
	return out, nil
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
	if len(rawItems) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(rawItems))
	for _, raw := range rawItems {
		if strings.ContainsRune(raw, '\x00') {
			return nil, fmt.Errorf("invalid --prefetch-url %q: must not contain control characters", raw)
		}
		parts, err := splitPrefetchEntries(raw)
		if err != nil {
			return nil, err
		}
		for _, part := range parts {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			normalized, err := normalizePrefetchURL(trimmed)
			if err != nil {
				return nil, err
			}
			if seen[normalized] {
				continue
			}
			seen[normalized] = true
			out = append(out, normalized)
			if len(out) > MaxPrefetchURLs {
				return nil, fmt.Errorf("too many --prefetch-url entries (%d): maximum is %d", len(out), MaxPrefetchURLs)
			}
		}
	}
	joined := strings.Join(out, "\n")
	if utf8.RuneCountInString(joined) > MaxPrefetchURLsLen {
		return nil, fmt.Errorf("serialized prefetch URLs exceed maximum length of %d characters (got %d)", MaxPrefetchURLsLen, utf8.RuneCountInString(joined))
	}
	return out, nil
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
	if items, isJSON, err := decodeJSONStringArray(raw, label); isJSON {
		if err != nil {
			return nil, err
		}
		var out []string
		for _, item := range items {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, nil
	}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		for _, part := range strings.Split(line, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out, nil
}

func splitPrefetchEntries(raw string) ([]string, error) {
	if items, isJSON, err := decodeJSONStringArray(raw, "--prefetch-url"); isJSON {
		if err != nil {
			return nil, err
		}
		return items, nil
	}
	return strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n"), nil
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
		// Fail closed on unknown caller visibility.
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

	targetHost, _, _, _ := domain.SplitHostOwnerRepo(targetRepo)
	targetMeta, err := reader.GetRepositoryMetadata(ctx, targetRepo)
	if err != nil {
		return contextRepoResolution{}, fmt.Errorf("query target repository %q visibility: %w", targetRepo, err)
	}
	if targetMeta.ID <= 0 {
		return contextRepoResolution{}, fmt.Errorf("target repository %q returned invalid numeric id %d", targetRepo, targetMeta.ID)
	}
	targetVis := normalizedVisibility(targetMeta)
	if targetVis == "" {
		return contextRepoResolution{}, fmt.Errorf("target repository %q returned unknown visibility (failing closed)", targetRepo)
	}

	ids := make([]string, 0, len(repos))
	for _, repo := range repos {
		lookupRef := repo
		if targetHost != "" {
			lookupRef = targetHost + "/" + repo
		}
		siblingMeta, metaErr := reader.GetRepositoryMetadata(ctx, lookupRef)
		if metaErr != nil {
			return contextRepoResolution{}, fmt.Errorf("query context repository %q metadata: %w", repo, metaErr)
		}
		if siblingMeta.ID <= 0 {
			return contextRepoResolution{}, fmt.Errorf("context repository %q returned invalid numeric id %d", repo, siblingMeta.ID)
		}
		siblingVis := normalizedVisibility(siblingMeta)
		if siblingVis == "" {
			return contextRepoResolution{}, fmt.Errorf("context repository %q returned unknown visibility (failing closed)", repo)
		}
		if !isVisibilityCompatible(targetMeta, siblingMeta) {
			return contextRepoResolution{}, fmt.Errorf(
				"refusing to attach %s context repository %q to %s target repository %q: public callers may only reference public context repos; internal callers may only reference public or internal context repos",
				siblingVis, repo, targetVis, targetRepo,
			)
		}
		ids = append(ids, strconv.FormatInt(siblingMeta.ID, 10))
	}

	emitIDs := targetVis == "private" || targetVis == "internal"
	return contextRepoResolution{
		Repos: repos,
		IDs:   ids,
		Emit:  emitIDs,
	}, nil
}
