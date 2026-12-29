package scanner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	ghcrHost       = "https://ghcr.io"
	dockerHubHost  = "https://registry-1.docker.io"
	manifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json"
)

type RegistryClient struct {
	httpClient *http.Client
}

func NewRegistryClient(client *http.Client) *RegistryClient {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &RegistryClient{httpClient: client}
}

var semverTagRe = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?(?:-([A-Za-z0-9._-]+))?$`)

type parsedVer struct {
	raw    string
	major  int
	minor  int
	patch  int
	suffix string
}

func isPrereleaseSuffix(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	for _, p := range []string{"rc", "alpha", "beta", "dev", "pre", "canary", "nightly", "snapshot", "experimental"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func parseVersionTag(tag string) (parsedVer, bool) {
	m := semverTagRe.FindStringSubmatch(tag)
	if len(m) == 0 {
		return parsedVer{}, false
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	pat := 0
	if m[3] != "" {
		pat, _ = strconv.Atoi(m[3])
	}
	return parsedVer{
		raw:    tag,
		major:  maj,
		minor:  min,
		patch:  pat,
		suffix: m[4],
	}, true
}

func compareParsedVer(a, b parsedVer) int {
	if a.major != b.major {
		return a.major - b.major
	}
	if a.minor != b.minor {
		return a.minor - b.minor
	}
	if a.patch != b.patch {
		return a.patch - b.patch
	}
	// Stable release (empty suffix) beats prerelease suffix at same major.minor.patch
	if a.suffix == "" && isPrereleaseSuffix(b.suffix) {
		return 1
	}
	if isPrereleaseSuffix(a.suffix) && b.suffix == "" {
		return -1
	}
	return 0
}

func dockerHubHostAndRepo(repo string) (host, normalizedRepo, tokenURL string) {
	if !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	return dockerHubHost, repo, fmt.Sprintf("https://auth.docker.io/token?service=registry.docker.io&scope=repository:%s:pull", repo)
}

func parseRegistryHostAndRepo(imageRepo string) (host, repo, tokenURL string) {
	domain, path := NormalizeDockerRepo(imageRepo)
	switch domain {
	case "ghcr.io":
		path = strings.ToLower(path)
		return ghcrHost, path, fmt.Sprintf(ghcrHost+"/token?service=ghcr.io&scope=%s", url.QueryEscape("repository:"+path+":pull"))
	case "lscr.io":
		return "https://lscr.io", path, fmt.Sprintf("https://lscr.io/token?scope=repository:%s:pull", path)
	case "docker.io":
		return dockerHubHostAndRepo(path)
	default:
		return "https://" + domain, path, ""
	}
}

func parseWWWAuthenticateBearer(hdr, fallbackRepo string) string {
	idx := strings.Index(strings.ToLower(hdr), "bearer ")
	if idx < 0 {
		return ""
	}
	rest := hdr[idx+len("bearer "):]
	params := make(map[string]string)
	for _, part := range strings.Split(rest, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.Trim(strings.TrimSpace(kv[1]), `"`)
		params[k] = v
	}
	realm := params["realm"]
	u, err := url.Parse(realm)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return ""
	}
	q := u.Query()
	if params["service"] != "" {
		q.Set("service", params["service"])
	}
	if params["scope"] != "" {
		q.Set("scope", params["scope"])
	} else if fallbackRepo != "" {
		q.Set("scope", "repository:"+fallbackRepo+":pull")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func parseNextLinkURL(baseURL, linkHdr string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	for _, seg := range strings.Split(linkHdr, ",") {
		if !strings.Contains(strings.ToLower(seg), `rel="next"`) && !strings.Contains(strings.ToLower(seg), "rel=next") {
			continue
		}
		start := strings.IndexByte(seg, '<')
		end := strings.IndexByte(seg, '>')
		if start < 0 || end <= start+1 {
			continue
		}
		rel, err := url.Parse(strings.TrimSpace(seg[start+1 : end]))
		if err != nil {
			continue
		}
		next := base.ResolveReference(rel)
		if !strings.EqualFold(next.Scheme, base.Scheme) || !strings.EqualFold(next.Host, base.Host) {
			return ""
		}
		return next.String()
	}
	return ""
}

func (r *RegistryClient) fetchToken(ctx context.Context, tokenURL string) string {
	if tokenURL == "" || r.httpClient == nil {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return ""
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	if body.Token != "" {
		return body.Token
	}
	return body.AccessToken
}

func (r *RegistryClient) fetchRemoteDigest(ctx context.Context, host, repo, tag, token string) (string, string) {
	if r.httpClient == nil {
		return "", ""
	}
	reqURL := fmt.Sprintf("%s/v2/%s/manifests/%s", host, repo, url.PathEscape(tag))
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, reqURL, nil)
	if err != nil {
		return "", ""
	}
	req.Header.Set("Accept", manifestAccept)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", resp.Header.Get("WWW-Authenticate")
	}
	return resp.Header.Get("Docker-Content-Digest"), resp.Header.Get("WWW-Authenticate")
}

func (r *RegistryClient) fetchTagsList(ctx context.Context, host, repo, token string) ([]string, string, error) {
	if r.httpClient == nil {
		return nil, token, fmt.Errorf("http client is nil")
	}
	// Large registries may list thousands of build tags before a versioned release.
	const pageSize, maxPages = 1000, 100
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	nextURL := fmt.Sprintf("%s/v2/%s/tags/list?n=%d", host, repo, pageSize)
	var allTags []string
	seenURLs := make(map[string]bool)
	discoveredChallenge := false

	for page := 0; page < maxPages && nextURL != ""; page++ {
		if seenURLs[nextURL] {
			break
		}
		seenURLs[nextURL] = true

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, nextURL, nil)
		if err != nil {
			return allTags, token, err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := r.httpClient.Do(req)
		if err != nil {
			return allTags, token, err
		}
		if resp.StatusCode == http.StatusUnauthorized && !discoveredChallenge && (token == "" || host == ghcrHost) {
			discoveredChallenge = true
			wwwAuth := resp.Header.Get("WWW-Authenticate")
			resp.Body.Close()
			if bearerURL := parseWWWAuthenticateBearer(wwwAuth, repo); bearerURL != "" {
				if newTok := r.fetchToken(ctx, bearerURL); newTok != "" {
					token = newTok
					delete(seenURLs, nextURL)
					page--
					continue
				}
			}
			return allTags, token, fmt.Errorf("registry returned HTTP 401")
		}
		if resp.StatusCode != http.StatusOK {
			status := resp.StatusCode
			resp.Body.Close()
			return allTags, token, fmt.Errorf("registry returned HTTP %d", status)
		}
		var payload struct {
			Tags []string `json:"tags"`
		}
		decErr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload)
		linkHdr := strings.Join(resp.Header.Values("Link"), ", ")
		resp.Body.Close()
		if decErr != nil {
			return allTags, token, decErr
		}
		allTags = append(allTags, payload.Tags...)
		nextURL = parseNextLinkURL(nextURL, linkHdr)
	}
	if nextURL != "" {
		return allTags, token, fmt.Errorf("incomplete registry tag pagination")
	}
	return allTags, token, nil
}

func (r *RegistryClient) resolveDigestAndToken(ctx context.Context, host, repo, currentTag, tokenURL string) (string, string) {
	token := r.fetchToken(ctx, tokenURL)
	remoteDigest, wwwAuth := r.fetchRemoteDigest(ctx, host, repo, currentTag, token)
	if remoteDigest == "" && (token == "" || host == ghcrHost) && wwwAuth != "" {
		if bearerURL := parseWWWAuthenticateBearer(wwwAuth, repo); bearerURL != "" {
			if tok := r.fetchToken(ctx, bearerURL); tok != "" {
				token = tok
				remoteDigest, _ = r.fetchRemoteDigest(ctx, host, repo, currentTag, token)
			}
		}
	}
	return remoteDigest, token
}

func parseCurrentTagSemver(currentTag string) (parsedVer, bool) {
	if curParsed, ok := parseVersionTag(currentTag); ok {
		return curParsed, true
	}
	if strings.Contains(currentTag, "-") {
		parts := strings.SplitN(currentTag, "-", 2)
		if maj, err := strconv.Atoi(parts[0]); err == nil {
			return parsedVer{raw: currentTag, major: maj, suffix: parts[1]}, true
		}
	}
	return parsedVer{}, false
}

var registryTagRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

// Keep every valid tag for manual selection, including channels and build variants.
func splitRegistryTags(rawTags []string) (versions []parsedVer, aliases []string) {
	seen := make(map[string]bool, len(rawTags))
	for _, tag := range rawTags {
		if seen[tag] || !registryTagRE.MatchString(tag) {
			continue
		}
		seen[tag] = true
		if v, ok := parseVersionTag(tag); ok {
			versions = append(versions, v)
		} else {
			aliases = append(aliases, tag)
		}
	}
	sort.SliceStable(versions, func(i, j int) bool {
		a, b := versions[i], versions[j]
		if cmp := compareParsedVer(a, b); cmp != 0 {
			return cmp > 0
		}
		return a.suffix == "" && b.suffix != ""
	})
	return versions, aliases
}

// Apply release and flavor policy only to the recommended update.
func updateCandidates(versions []parsedVer, current parsedVer, pinned, stableOnly bool) []parsedVer {
	if !pinned && !stableOnly {
		return versions
	}
	var candidates []parsedVer
	prerelease := isPrereleaseSuffix(current.suffix)
	for _, v := range versions {
		if stableOnly && v.suffix != "" && !strings.EqualFold(v.suffix, "stable") {
			continue
		}
		if pinned && v.suffix != current.suffix && (!prerelease || v.suffix != "") {
			continue
		}
		candidates = append(candidates, v)
	}
	return candidates
}

func topCandidateTags(candidates []parsedVer, limit int) []string {
	tags := make([]string, min(len(candidates), limit))
	for i := range tags {
		tags[i] = candidates[i].raw
	}
	return tags
}

func containsTag(tags []string, target string) bool {
	for _, t := range tags {
		if t == target {
			return true
		}
	}
	return false
}

func (r *RegistryClient) hasLatestTag(ctx context.Context, host, repo, currentTag, token string, rawTags []string) bool {
	if currentTag == "latest" || containsTag(rawTags, "latest") {
		return true
	}
	digest, _ := r.fetchRemoteDigest(ctx, host, repo, "latest", token)
	return digest != ""
}

func ensureTargetTagsIncluded(availableTags []string, currentTag, latestVersion string, includeLatest bool) []string {
	if len(availableTags) == 0 {
		availableTags = []string{currentTag}
	}
	if includeLatest && !containsTag(availableTags, "latest") {
		availableTags = append([]string{"latest"}, availableTags...)
	}
	if latestVersion != "" && !containsTag(availableTags, latestVersion) {
		availableTags = append(availableTags, latestVersion)
	}
	if currentTag != "" && !containsTag(availableTags, currentTag) {
		availableTags = append(availableTags, currentTag)
	}
	return availableTags
}

func selectImageUpdateTarget(currentTag, currentDigest, remoteDigest string, curParsed parsedVer, curIsSemver bool, candidates []parsedVer) (string, bool) {
	if IsFloatingTag(currentTag) {
		latest := currentTag
		if len(candidates) > 0 {
			latest = candidates[0].raw
		}
		return latest, currentDigest != "" && remoteDigest != "" && currentDigest != remoteDigest
	}
	if curIsSemver && len(candidates) > 0 {
		best := candidates[0]
		for _, c := range candidates {
			if c.major == curParsed.major {
				best = c
				break
			}
		}
		if compareParsedVer(best, curParsed) > 0 {
			return best.raw, true
		}
	}
	return currentTag, false
}

func hasFlavorSuffix(curParsed parsedVer, curIsSemver bool) bool {
	return curIsSemver && curParsed.suffix != "" && !isPrereleaseSuffix(curParsed.suffix)
}

// ImageUpdateCheck holds the resolved registry update result for a Docker image reference.
type ImageUpdateCheck struct {
	LatestVersion   string
	AvailableTags   []string
	DefaultTags     []string
	RemoteDigest    string
	ResolvedVersion string
	Outdated        bool
}

func (r *RegistryClient) resolveDigestMatchingTag(ctx context.Context, host, repo, currentDigest, token string, tags []string) string {
	if currentDigest == "" || len(tags) == 0 || r.httpClient == nil {
		return ""
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	for _, tag := range tags {
		if resolveCtx.Err() != nil {
			break
		}
		digest, _ := r.fetchRemoteDigest(resolveCtx, host, repo, tag, token)
		if digest != "" && digest == currentDigest {
			return tag
		}
	}
	return ""
}

func (r *RegistryClient) CheckImageUpdatesDetailed(ctx context.Context, imageRef string, currentDigest string, resolveFloatingDigest bool) (ImageUpdateCheck, error) {
	check, prepareTags, err := r.checkImageUpdates(ctx, imageRef, currentDigest, resolveFloatingDigest)
	if prepareTags != nil {
		check.DefaultTags = prepareTags(ctx)
	}
	return check, err
}

// The optional second step sorts AvailableTags in place and returns the
// default subset. Node scans can run it concurrently with other image checks.
func (r *RegistryClient) checkImageUpdates(ctx context.Context, imageRef, currentDigest string, resolveFloatingDigest bool) (ImageUpdateCheck, func(context.Context) []string, error) {
	imageRepo, currentTag := SplitImageRepoAndTag(imageRef)
	host, repo, tokenURL := parseRegistryHostAndRepo(imageRepo)
	remoteDigest, token := r.resolveDigestAndToken(ctx, host, repo, currentTag, tokenURL)

	rawTags, resolvedToken, tagsErr := r.fetchTagsList(ctx, host, repo, token)
	if tagsErr != nil && remoteDigest == "" && len(rawTags) == 0 {
		return ImageUpdateCheck{
			LatestVersion: currentTag,
			AvailableTags: []string{currentTag},
		}, nil, tagsErr
	}

	floating := IsFloatingTag(currentTag)
	curParsed, curIsSemver := parseCurrentTagSemver(currentTag)
	if floating {
		curIsSemver = false // "1-latest" is a channel, not a pinned flavor.
	}
	includeLatest := !hasFlavorSuffix(curParsed, curIsSemver) && r.hasLatestTag(ctx, host, repo, currentTag, resolvedToken, rawTags)
	versions, aliases := splitRegistryTags(rawTags)
	candidates := updateCandidates(versions, curParsed, curIsSemver, floating)
	latestVersion, outdated := selectImageUpdateTarget(currentTag, currentDigest, remoteDigest, curParsed, curIsSemver, candidates)

	// Partial lists can populate the picker but cannot establish the latest release.
	if tagsErr != nil {
		latestVersion = currentTag
		outdated = floating && currentDigest != "" && remoteDigest != "" && currentDigest != remoteDigest
	}

	availableTags := append(topCandidateTags(versions, len(versions)), aliases...)
	if floating && !containsTag(availableTags, currentTag) {
		availableTags = append([]string{currentTag}, availableTags...)
	}
	availableTags = ensureTargetTagsIncluded(availableTags, currentTag, latestVersion, includeLatest)

	resolvedVersion := ""
	if resolveFloatingDigest && host == ghcrHost && floating && currentDigest != "" {
		// Keep one of the five lookups for the newest stable release even
		// when a project publishes many preview builds or image variants.
		const maxProbes = 5
		probes := topCandidateTags(versions, maxProbes)
		if len(probes) == maxProbes && len(candidates) > 0 && !containsTag(probes, candidates[0].raw) {
			probes[maxProbes-1] = candidates[0].raw
		}
		resolvedVersion = r.resolveDigestMatchingTag(ctx, host, repo, currentDigest, resolvedToken, probes)
	}

	// Only reorder the menu. Recommendations and digest probes use version order.
	var prepareTags func(context.Context) []string
	if len(availableTags) > 1 {
		prepareTags = func(ctx context.Context) []string {
			dates := r.sortTagsByDate(ctx, host, repo, resolvedToken, currentTag, latestVersion, availableTags)
			return dates.defaultTags(availableTags, currentTag, latestVersion)
		}
	}
	return ImageUpdateCheck{
		LatestVersion:   latestVersion,
		AvailableTags:   availableTags,
		RemoteDigest:    remoteDigest,
		ResolvedVersion: resolvedVersion,
		Outdated:        outdated,
	}, prepareTags, nil
}

func (r *RegistryClient) CheckImageUpdates(ctx context.Context, imageRef string, currentDigest string) (latestVersion string, availableTags []string, remoteDigest string, outdated bool, err error) {
	res, err := r.CheckImageUpdatesDetailed(ctx, imageRef, currentDigest, false)
	return res.LatestVersion, res.AvailableTags, res.RemoteDigest, res.Outdated, err
}
