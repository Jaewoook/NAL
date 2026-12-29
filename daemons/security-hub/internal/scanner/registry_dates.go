package scanner

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// A registry may have tens of thousands of tags. Date discovery is optional
// and must not turn a scan into one manifest download per tag.
const (
	tagDateTimeout = 4 * time.Second
	maxDatePages   = 20
	maxBuildProbes = 12
)

type tagDates map[string]time.Time

func (dates tagDates) record(tag string, date time.Time) {
	if date.After(dates[tag]) {
		dates[tag] = date
	}
}

func parseTagDate(raw string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, raw)
	return t
}

func (r *RegistryClient) sortTagsByDate(ctx context.Context, host, repo, token, current, latest string, tags []string) tagDates {
	if len(tags) < 2 || ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, tagDateTimeout)
	defer cancel()
	dates := make(tagDates)
	// Reserve time for a manifest fallback if publication metadata stalls.
	bulkCtx, stop := context.WithTimeout(ctx, tagDateTimeout/2)
	r.lookupPublishedDates(bulkCtx, host, repo, dates)
	stop()

	for _, tag := range dates.buildProbes(tags, current, latest) {
		if ctx.Err() != nil {
			break
		}
		date, status := r.lookupBuildDate(ctx, host+"/v2/"+repo, token, tag)
		if status == http.StatusTooManyRequests || status == http.StatusUnauthorized || status == http.StatusForbidden {
			break
		}
		dates.record(tag, date)
	}
	if len(dates) > 0 {
		slices.SortStableFunc(tags, func(a, b string) int { return dates[b].Compare(dates[a]) })
	}
	return dates
}

// defaultTags keeps the scan order. Omit the extra field when there is
// nothing to hide, so old clients and unfiltered menus can use AvailableTags.
func (dates tagDates) defaultTags(tags []string, current, recommended string) []string {
	const recentLimit = 10
	installed, versioned := parseVersionTag(current)
	baseline := dates[current]
	// Major-only tags (e.g. postgres:16) roll forward. Treat them as
	// channels only in this menu, without changing update recommendations.
	recentOnly := IsFloatingTag(current) || decimalIdentifier(current) || (!versioned && baseline.IsZero())
	show := func(index int, tag string) bool {
		if tag == current || tag == recommended {
			return true
		}
		if recentOnly {
			return index < recentLimit
		}

		channel := IsFloatingTag(tag)
		if versioned && !channel {
			if candidate, ok := parseVersionTag(tag); ok {
				if order, comparable := compareTargetVersions(candidate, installed); comparable {
					return order > 0
				}
			}
		}
		published := dates[tag]
		if !baseline.IsZero() && !published.IsZero() {
			return published.After(baseline)
		}
		// An unknown timestamp is not evidence that a channel is older.
		// Keep named channels even after long lists of numbered releases.
		return channel || (index < recentLimit && !published.IsZero())
	}

	var visible []string
	for i, tag := range tags {
		if show(i, tag) {
			visible = append(visible, tag)
		}
	}
	if len(visible) == len(tags) {
		return nil
	}
	return visible
}

// Compare prerelease identifiers for display only. Recommendation and digest
// resolution retain their existing release-channel and flavor rules.
func compareTargetVersions(a, b parsedVer) (order int, comparable bool) {
	if order := compareParsedVer(a, b); order != 0 {
		return order, true
	}
	if a.suffix == b.suffix {
		return 0, true
	}
	// Different builds of the same release (e.g. Alpine variants) need dates.
	if !isPrereleaseSuffix(a.suffix) || !isPrereleaseSuffix(b.suffix) {
		return 0, false
	}
	return slices.CompareFunc(strings.Split(a.suffix, "."), strings.Split(b.suffix, "."), func(x, y string) int {
		// Numeric identifiers precede text and compare by magnitude, e.g. rc.10 > rc.2.
		xn, yn := decimalIdentifier(x), decimalIdentifier(y)
		if xn != yn {
			if xn {
				return -1
			}
			return 1
		}
		if xn {
			if order := cmp.Compare(len(x), len(y)); order != 0 {
				return order
			}
		}
		return strings.Compare(x, y)
	}), true
}

func decimalIdentifier(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

func (dates tagDates) buildProbes(tags []string, current, latest string) []string {
	// Give the selected targets and rolling channels a chance even if the
	// registry lists thousands of numeric versions before them.
	probes := make([]string, 0, maxBuildProbes)
	add := func(tag string) {
		if len(probes) < maxBuildProbes && dates[tag].IsZero() && registryTagRE.MatchString(tag) && !slices.Contains(probes, tag) {
			probes = append(probes, tag)
		}
	}
	add(current)
	add(latest)
	for _, tag := range tags {
		if IsFloatingTag(tag) {
			add(tag)
		}
		if len(probes) >= maxBuildProbes/2 {
			break
		}
	}
	for _, tag := range tags {
		add(tag)
		if len(probes) == maxBuildProbes {
			break
		}
	}
	return probes
}

// Registry credentials belong only on requests to the image registry. Public
// metadata APIs are queried anonymously, even when the registry uses a token.
func (r *RegistryClient) dateJSON(ctx context.Context, endpoint, token, accept string, dst any) (http.Header, int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil || ctx.Err() != nil {
		return nil, 0
	}
	req.Header.Set("Accept", accept)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst); err != nil {
		return nil, 0
	}
	return resp.Header, http.StatusOK
}

// The OCI tags/list response contains names only. Use bulk publication
// metadata when available, but never add or drop tags based on these APIs.
func (r *RegistryClient) lookupPublishedDates(ctx context.Context, host, repo string, dates tagDates) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return
	}
	owner, name = url.PathEscape(owner), url.PathEscape(name)
	kind := "orgs"
	for page := 1; page <= maxDatePages && ctx.Err() == nil; page++ {
		switch host {
		case dockerHubHost:
			endpoint := fmt.Sprintf("https://hub.docker.com/v2/namespaces/%s/repositories/%s/tags?page_size=100&page=%d", owner, name, page)
			var result struct {
				Next    string
				Results []struct {
					Name   string
					Pushed string `json:"tag_last_pushed"`
				}
			}
			if _, status := r.dateJSON(ctx, endpoint, "", "application/json", &result); status != http.StatusOK {
				return
			}
			for _, tag := range result.Results {
				dates.record(tag.Name, parseTagDate(tag.Pushed))
			}
			if result.Next == "" || len(result.Results) == 0 {
				return
			}
		case ghcrHost:
			endpoint := fmt.Sprintf("https://api.github.com/%s/%s/packages/container/%s/versions?per_page=100&page=%d", kind, owner, name, page)
			var versions []struct {
				Created  string `json:"created_at"`
				Metadata struct{ Container struct{ Tags []string } }
			}
			header, status := r.dateJSON(ctx, endpoint, "", "application/vnd.github+json", &versions)
			if status == http.StatusNotFound && page == 1 && kind == "orgs" {
				kind = "users"
				page--
				continue
			}
			if status != http.StatusOK {
				return
			}
			for _, version := range versions {
				published := parseTagDate(version.Created)
				for _, tag := range version.Metadata.Container.Tags {
					dates.record(tag, published)
				}
			}
			if len(versions) == 0 || parseNextLinkURL(endpoint, strings.Join(header.Values("Link"), ",")) == "" {
				return
			}
		case "https://quay.io":
			endpoint := fmt.Sprintf("https://quay.io/api/v1/repository/%s/tag/?onlyActiveTags=true&limit=100&page=%d", repo, page)
			var result struct {
				More bool `json:"has_additional"`
				Tags []struct {
					Name  string
					Start int64 `json:"start_ts"`
				}
			}
			if _, status := r.dateJSON(ctx, endpoint, "", "application/json", &result); status != http.StatusOK {
				return
			}
			for _, tag := range result.Tags {
				if tag.Start > 0 {
					dates.record(tag.Name, time.Unix(tag.Start, 0))
				}
			}
			if !result.More || len(result.Tags) == 0 {
				return
			}
		default:
			return
		}
	}
}

var imageDigestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type platformManifest struct {
	Digest      string
	Platform    struct{ OS, Architecture string }
	Annotations map[string]string
}

type datedManifest struct {
	Annotations map[string]string
	Config      struct{ Digest string }
	Manifests   []platformManifest
}

func (m datedManifest) linuxImage() platformManifest {
	var fallback platformManifest
	for _, child := range m.Manifests {
		if child.Platform.OS != "linux" || !imageDigestRE.MatchString(child.Digest) {
			continue
		}
		if child.Platform.Architecture == runtime.GOARCH {
			return child
		}
		if fallback.Digest == "" {
			fallback = child
		}
	}
	return fallback
}

// Read at most one platform manifest and its config. Never pull image layers.
func (r *RegistryClient) lookupBuildDate(ctx context.Context, base, token, tag string) (time.Time, int) {
	ref := tag
	for range 2 {
		var manifest datedManifest
		_, status := r.dateJSON(ctx, base+"/manifests/"+ref, token, manifestAccept, &manifest)
		if status != http.StatusOK {
			return time.Time{}, status
		}
		if created := parseTagDate(manifest.Annotations["org.opencontainers.image.created"]); !created.IsZero() {
			return created, status
		}
		if digest := manifest.Config.Digest; imageDigestRE.MatchString(digest) {
			var config struct{ Created string }
			_, status = r.dateJSON(ctx, base+"/blobs/"+digest, token, "application/octet-stream", &config)
			if status != http.StatusOK {
				return time.Time{}, status
			}
			return parseTagDate(config.Created), status
		}
		child := manifest.linuxImage()
		if created := parseTagDate(child.Annotations["org.opencontainers.image.created"]); !created.IsZero() {
			return created, status
		}
		ref = child.Digest
		if ref == "" {
			break
		}
	}
	return time.Time{}, 0
}
