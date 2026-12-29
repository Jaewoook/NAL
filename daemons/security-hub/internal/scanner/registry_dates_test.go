package scanner

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func dateResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestRegistryTagDateOrder(t *testing.T) {
	for _, tc := range []struct {
		image, apiHost, path, first, second string
	}{
		{"postgres:1.0", "hub.docker.com", "/v2/namespaces/library/repositories/postgres/tags",
			`{"next":"https://hub.docker.com/v2/namespaces/library/repositories/postgres/tags?page=2","results":[{"name":"2.0","tag_last_pushed":"2025-01-01T00:00:00Z","last_updated":"2030-02-01T00:00:00Z"},{"name":"1.0","tag_last_pushed":"bad"}]}`,
			`{"results":[{"name":"1.1","tag_last_pushed":"2025-01-02T00:00:00Z"},{"name":"dev","tag_last_pushed":"2025-01-03T00:00:00Z"}]}`},
		{"ghcr.io/org/app:1.0", "api.github.com", "/orgs/org/packages/container/app/versions",
			`[{"created_at":"2025-01-01T00:00:00Z","updated_at":"2030-02-01T00:00:00Z","metadata":{"container":{"tags":["2.0"]}}}]`,
			`[{"created_at":"2025-01-03T00:00:00Z","metadata":{"container":{"tags":["dev","unlisted"]}}},{"created_at":"2025-01-02T00:00:00Z","metadata":{"container":{"tags":["1.1"]}}}]`},
		{"quay.io/org/app:1.0", "quay.io", "/api/v1/repository/org/app/tag/",
			`{"tags":[{"name":"2.0","start_ts":1735689600}],"has_additional":true}`,
			`{"tags":[{"name":"1.1","start_ts":1735776000},{"name":"dev","start_ts":1735862400}]}`},
	} {
		t.Run(tc.image, func(t *testing.T) {
			client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.URL.Path == "/token":
					return dateResponse(`{"token":"registry-only"}`), nil
				case strings.HasSuffix(req.URL.Path, "/tags/list"):
					return dateResponse(`{"tags":["1.0","2.0","1.1","dev","rc","alias","nightly"]}`), nil
				case req.URL.Host == tc.apiHost && req.URL.Path == tc.path:
					if req.Header.Get("Authorization") != "" {
						t.Error("sent registry token to public metadata endpoint")
					}
					if req.URL.Query().Get("page") == "2" {
						return dateResponse(tc.second), nil
					}
					res := dateResponse(tc.first)
					res.Header.Set("Link", `<?page=2>; rel="next"`)
					return res, nil
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/manifests/rc"):
					return dateResponse(`{"annotations":{"org.opencontainers.image.created":"2025-01-02T19:00:00-05:00"}}`), nil
				}
				return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
			})})
			got, err := client.CheckImageUpdatesDetailed(context.Background(), tc.image, "", false)
			want := []string{"dev", "rc", "1.1", "2.0", "1.0", "alias", "nightly"}
			if !slices.Equal(got.DefaultTags, []string{"dev", "rc", "1.1", "2.0", "1.0", "nightly"}) {
				t.Fatalf("missing channels or newer versions for undated current tag: %v", got.DefaultTags)
			}
			if err != nil || got.LatestVersion != "1.1" || !got.Outdated || !slices.Equal(got.AvailableTags, want) {
				t.Fatalf("expected menu %v, same-major recommendation 1.1, got %+v, %v", want, got, err)
			}
		})
	}
}

func TestRegistryBuildDateFallback(t *testing.T) {
	child := "sha256:" + strings.Repeat("a", 64)
	cfg := "sha256:" + strings.Repeat("b", 64)
	client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v2/org/app/tags/list":
			return dateResponse(`{"tags":["2.0","1.0","main","test"]}`), nil
		case "/v2/org/app/manifests/1.0":
			return dateResponse(fmt.Sprintf(`{"manifests":[{"platform":{"os":"unknown","architecture":"unknown"},"digest":"skip"},{"platform":{"os":"linux","architecture":"amd64"},"digest":%q}]}`, child)), nil
		case "/v2/org/app/manifests/" + child:
			return dateResponse(fmt.Sprintf(`{"config":{"digest":%q},"layers":[{"digest":"unused"}]}`, cfg)), nil
		case "/v2/org/app/blobs/" + cfg:
			return dateResponse(`{"created":"2026-01-01T00:00:00Z"}`), nil
		case "/v2/org/app/manifests/2.0":
			return dateResponse(`{"annotations":{"org.opencontainers.image.created":"2024-03-01T00:00:00Z"}}`), nil
		case "/v2/org/app/manifests/main":
			if req.Method == http.MethodHead {
				res := dateResponse("")
				res.Header.Set("Docker-Content-Digest", "sha256:now")
				return res, nil
			}
		case "/v2/org/app/blobs/unused", "/v2/org/app/manifests/skip":
			t.Error("should not fetch layers or attestations")
		}
		return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
	})})
	got, err := client.CheckImageUpdatesDetailed(context.Background(), "registry.example/org/app:main", "sha256:old", false)
	if err != nil || got.LatestVersion != "2.0" || !got.Outdated || !slices.Equal(got.AvailableTags, []string{"1.0", "2.0", "main", "test"}) {
		t.Fatalf("unexpected fallback or digest result %+v, %v", got, err)
	}
}

func TestTagDatesPartialMetadataAndRequestLimits(t *testing.T) {
	tags := []string{"latest", "1.0", "1.1", "dev"}
	for i := range 44202 {
		tags = append(tags, fmt.Sprintf("build-%d", i))
	}
	for _, limited := range []bool{true, false} {
		t.Run(fmt.Sprintf("rate_limited_%t", limited), func(t *testing.T) {
			got := slices.Clone(tags)
			pages, probes := 0, 0
			client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if _, ok := req.Context().Deadline(); !ok {
					t.Fatal("date requests must have a deadline")
				}
				if req.URL.Host == "hub.docker.com" {
					pages++
					if pages == 1 {
						return dateResponse(`{"results":[{"name":"dev","tag_last_pushed":"2026-06-20T00:00:00Z"}],"next":"https://elsewhere.invalid"}`), nil
					}
					return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
				}
				if req.URL.Host != "registry-1.docker.io" || req.Header.Get("Authorization") != "Bearer test" || strings.HasSuffix(req.URL.Path, "/dev") {
					t.Fatalf("unexpected fallback %s", req.URL)
				}
				probes++
				if limited {
					return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
				}
				return dateResponse(`{"annotations":{"org.opencontainers.image.created":"unknown"}}`), nil
			})})
			client.sortTagsByDate(context.Background(), dockerHubHost, "library/app", "test", "latest", "1.1", got)
			wantProbes := maxBuildProbes
			if limited {
				wantProbes = 1
			}
			if pages != 2 || probes != wantProbes {
				t.Fatalf("got %d pages, %d probes", pages, probes)
			}
			if got[0] != "dev" || !slices.Equal(got[1:4], tags[:3]) || !slices.Equal(got[4:], tags[4:]) {
				t.Fatal("lost partial dates or changed order of undated tags")
			}
		})
	}
}

func TestGHCRUserPackageDates(t *testing.T) {
	client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" || req.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected request %s", req.URL)
		}
		switch req.URL.EscapedPath() {
		case "/orgs/user/packages/container/nested%2Fapp/versions":
			return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
		case "/users/user/packages/container/nested%2Fapp/versions":
			return dateResponse(`[{"created_at":"2026-01-01T00:00:00Z","metadata":{"container":{"tags":["1.0","dev"]}}},{"created_at":"2026-02-01T00:00:00Z","metadata":{"container":{"tags":["dev"]}}}]`), nil
		}
		t.Fatalf("unexpected URL %s", req.URL)
		return nil, nil
	})})
	got := []string{"1.0", "dev"}
	client.sortTagsByDate(context.Background(), ghcrHost, "user/nested/app", "private", "dev", "1.0", got)
	if got[0] != "dev" {
		t.Fatal("expected newest package publication first")
	}
}

func TestTagDatesUnavailablePackageAPI(t *testing.T) {
	client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "api.github.com":
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
		case "ghcr.io":
			if req.Header.Get("Authorization") != "Bearer registry-only" {
				t.Error("missing registry authorization")
			}
			if req.URL.Path == "/v2/org/app/manifests/main" {
				return dateResponse(fmt.Sprintf(`{"manifests":[{"platform":{"os":"linux","architecture":"amd64"},"digest":"sha256:%s","annotations":{"org.opencontainers.image.created":"2026-05-20T01:00:00Z"}}]}`, strings.Repeat("e", 64))), nil
			}
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	})})
	got := []string{"2.0", "main", "alias"}
	client.sortTagsByDate(context.Background(), ghcrHost, "org/app", "registry-only", "main", "2.0", got)
	if !slices.Equal(got, []string{"main", "2.0", "alias"}) {
		t.Fatalf("missing index date fallback: %v", got)
	}
}

func TestDefaultTagsHybrid(t *testing.T) {
	dates := tagDates{
		"1.9.0":   time.Unix(50, 0), // Older version, republished later.
		"dev":     time.Unix(40, 0),
		"2.0.0":   time.Unix(30, 0),
		"build":   time.Unix(25, 0),
		"nightly": time.Unix(20, 0),
		"v2.1.0":  time.Unix(10, 0),
	}
	for _, tc := range []struct {
		current, recommended string
		tags, want           []string
	}{
		{"2.0.0", "2.1.0",
			[]string{"1.9.0", "dev", "2.0.0", "nightly", "v2.1.0", "2.1.0", "3.0.0-rc.1", "2.0.0-rc.1", "other"},
			[]string{"dev", "2.0.0", "v2.1.0", "2.1.0", "3.0.0-rc.1"}},
		{"build", "build",
			[]string{"1.9.0", "dev", "2.0.0", "build", "nightly", "v2.1.0", "other"},
			[]string{"1.9.0", "dev", "2.0.0", "build"}},
		{"2.0.0-rc.2", "2.0.0",
			[]string{"2.0.0", "2.0.0-rc.10", "2.0.0-rc.2", "2.0.0-rc.1", "2.0.0-beta.3"},
			[]string{"2.0.0", "2.0.0-rc.10", "2.0.0-rc.2"}},
		{"16.4-alpine", "16.6-alpine",
			[]string{"17.0-rc.1", "16.6-alpine", "16.5", "16.4-alpine", "16.3-alpine"},
			[]string{"17.0-rc.1", "16.6-alpine", "16.5", "16.4-alpine"}},
		{"1.0", "1.1", []string{"1.0", "1.1"}, nil},
	} {
		t.Run(tc.current, func(t *testing.T) {
			if got := dates.defaultTags(tc.tags, tc.current, tc.recommended); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDefaultTagsRecentLimitOnlyForFloatingOrUnknown(t *testing.T) {
	var releases []string
	for n := 16; n > 0; n-- {
		releases = append(releases, fmt.Sprintf("1.%d", n))
	}
	for _, current := range []string{"latest", "main", "16", "unresolved"} {
		tags := append(slices.Clone(releases), current)
		dates := tagDates{"latest": time.Unix(100, 0), "main": time.Unix(200, 0), "16": time.Unix(300, 0)}
		want := append(slices.Clone(releases[:10]), "1.2", current)
		if got := dates.defaultTags(tags, current, "1.2"); !slices.Equal(got, want) {
			t.Fatalf("%s got %v, want %v", current, got, want)
		}
	}
	got := tagDates(nil).defaultTags(releases, "1.2", "1.16")
	if !slices.Equal(got, releases[:15]) {
		t.Fatalf("unexpected cap on newer versions: %v", got)
	}
}

func TestDefaultTagsMissingChannelDates(t *testing.T) {
	// Channel visibility should not depend on how many numeric tags precede it.
	var tags []string
	for n := 12; n >= 0; n-- {
		tags = append(tags, fmt.Sprintf("2.%d", n))
	}
	tags = append(tags, "dev", "nightly", "other")
	dates := tagDates{"2.1": time.Unix(100, 0), "dev": time.Unix(50, 0)}
	want := append(slices.Clone(tags[:12]), "nightly")
	if got := dates.defaultTags(tags, "2.1", "2.12"); !slices.Equal(got, want) {
		t.Fatalf("expected only the undated channel alongside newer versions, got %v", got)
	}
	delete(dates, "2.1")
	want = append(slices.Clone(tags[:12]), "dev", "nightly")
	if got := dates.defaultTags(tags, "2.1", "2.12"); !slices.Equal(got, want) {
		t.Fatalf("expected both channels with no baseline, got %v", got)
	}
}

func TestDefaultTagsSameVersionVariants(t *testing.T) {
	tags := []string{"1.2.2-alpine3.22", "1.2.3-alpine3.21", "1.2.3-alpine3.20", "1.2.3-alpine3.19", "1.2.4-alpine3.20"}
	dates := tagDates{}
	for i, tag := range tags {
		dates[tag] = time.Unix(int64(len(tags)-i), 0)
	}
	// The republished 1.2.2 stays hidden. A different Alpine build of the
	// same release uses dates, and a higher app version still wins by version.
	want := []string{tags[1], tags[2], tags[4]}
	if got := dates.defaultTags(tags, tags[2], tags[2]); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestPublicationLookupReservesBuildTime(t *testing.T) {
	var bulkDeadline time.Time
	client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if !ok {
			t.Fatal("unbounded metadata request")
		}
		if req.URL.Host == "hub.docker.com" {
			bulkDeadline = deadline
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		}
		if bulkDeadline.IsZero() || !deadline.After(bulkDeadline) {
			t.Fatal("publication requests can exhaust the fallback budget")
		}
		return dateResponse(`{"annotations":{"org.opencontainers.image.created":"2026-01-01T00:00:00Z"}}`), nil
	})})
	dates := client.sortTagsByDate(context.Background(), dockerHubHost, "library/app", "", "1.0", "1.1", []string{"1.1", "1.0"})
	if len(dates) != 2 {
		t.Fatalf("missing build dates: %v", dates)
	}
}
