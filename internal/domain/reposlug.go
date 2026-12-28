package domain

import "strings"

// NormalizeRepoSlug parses a GitHub repository reference or git remote URL
// (owner/repo, host/owner/repo, https://host/owner/repo.git, git@host:owner/repo.git,
// ssh://git@host/owner/repo.git) into a lowercase host (if present) and canonical owner/repo slug.
func NormalizeRepoSlug(raw string) (host string, ownerRepo string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}

	// Strip scheme if present (https://, http://, ssh://, git://).
	if idx := strings.Index(s, "://"); idx != -1 {
		s = s[idx+3:]
		// Strip optional userinfo (e.g. git@).
		if at := strings.Index(s, "@"); at != -1 {
			slash := strings.Index(s, "/")
			if slash == -1 || at < slash {
				s = s[at+1:]
			}
		}
		// Split host and path.
		slash := strings.Index(s, "/")
		if slash == -1 {
			return "", "", false
		}
		host = stripPort(strings.ToLower(strings.TrimSpace(s[:slash])))
		s = s[slash+1:]
	} else if strings.Contains(s, ":") && !strings.Contains(s, "://") {
		// SCP-like SSH syntax: git@github.com:owner/repo.git
		colon := strings.Index(s, ":")
		left := s[:colon]
		right := s[colon+1:]
		if at := strings.Index(left, "@"); at != -1 {
			left = left[at+1:]
		}
		host = strings.ToLower(strings.TrimSpace(left))
		s = right
	}

	return normalizeRepoPath(host, s)
}

func normalizeRepoPath(host, s string) (string, string, bool) {
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSuffix(s, ".git")

	parts := strings.Split(s, "/")
	if len(parts) == 3 && host == "" {
		host = strings.ToLower(strings.TrimSpace(parts[0]))
		parts = parts[1:]
	}
	if len(parts) != 2 {
		return "", "", false
	}
	owner := strings.TrimSpace(parts[0])
	repo := strings.TrimSpace(parts[1])
	if owner == "" || repo == "" || strings.ContainsAny(owner, " \t\n\r") || strings.ContainsAny(repo, " \t\n\r") {
		return "", "", false
	}
	return host, owner + "/" + repo, true
}

// SplitOwnerRepo extracts owner and repo from an owner/repo or URL string.
func SplitOwnerRepo(raw string) (owner string, repo string, ok bool) {
	_, owner, repo, ok = SplitHostOwnerRepo(raw)
	return owner, repo, ok
}

// SplitHostOwnerRepo extracts optional hostname, owner, and repo from a repo slug or URL string.
func SplitHostOwnerRepo(raw string) (host string, owner string, repo string, ok bool) {
	h, slug, valid := NormalizeRepoSlug(raw)
	if !valid {
		return "", "", "", false
	}
	parts := strings.SplitN(slug, "/", 2)
	return h, parts[0], parts[1], true
}

// FormatRepoRef returns the canonical [HOST/]OWNER/REPO string, preserving any explicit host.
func FormatRepoRef(raw string) (string, bool) {
	host, slug, valid := NormalizeRepoSlug(raw)
	if !valid {
		return "", false
	}
	if host != "" {
		return host + "/" + slug, true
	}
	return slug, true
}

// RepoSlugsMatch reports whether two repository references identify the same repository.
// Comparison is case-insensitive on owner/repo, and also requires matching host when both specify one.
func RepoSlugsMatch(a string, b string) bool {
	hostA, slugA, okA := NormalizeRepoSlug(a)
	hostB, slugB, okB := NormalizeRepoSlug(b)
	if !okA || !okB {
		return false
	}
	if !strings.EqualFold(slugA, slugB) {
		return false
	}
	if hostA != "" && hostB != "" && !strings.EqualFold(hostA, hostB) {
		return false
	}
	return true
}

func stripPort(host string) string {
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		return host[:idx]
	}
	return host
}
