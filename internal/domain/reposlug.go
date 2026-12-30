package domain

import "strings"

func NormalizeRepoSlug(raw string) (host string, ownerRepo string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}

	if idx := strings.Index(s, "://"); idx != -1 {
		s = s[idx+3:]
		if at := strings.Index(s, "@"); at != -1 {
			slash := strings.Index(s, "/")
			if slash == -1 || at < slash {
				s = s[at+1:]
			}
		}
		slash := strings.Index(s, "/")
		if slash == -1 {
			return "", "", false
		}
		host = stripPort(strings.ToLower(strings.TrimSpace(s[:slash])))
		s = s[slash+1:]
	} else if strings.Contains(s, ":") && !strings.Contains(s, "://") {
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

func SplitOwnerRepo(raw string) (owner string, repo string, ok bool) {
	_, owner, repo, ok = SplitHostOwnerRepo(raw)
	return owner, repo, ok
}

func SplitHostOwnerRepo(raw string) (host string, owner string, repo string, ok bool) {
	h, slug, valid := NormalizeRepoSlug(raw)
	if !valid {
		return "", "", "", false
	}
	parts := strings.SplitN(slug, "/", 2)
	return h, parts[0], parts[1], true
}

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
