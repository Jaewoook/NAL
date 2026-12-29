package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseComposeImageRefs_EnvExpansionAndFloatingTags(t *testing.T) {
	root := t.TempDir()

	// 1. services/auth with ${VAR:-default} and .env override
	authDir := filepath.Join(root, "auth")
	_ = os.MkdirAll(authDir, 0755)
	_ = os.WriteFile(filepath.Join(authDir, "compose.yml"), []byte(`services:
  server:
    image: ${AUTHENTIK_IMAGE:-ghcr.io/goauthentik/server}:${AUTHENTIK_TAG:-2026.5.3}
    container_name: authentik-server
  worker:
    image: ${AUTHENTIK_IMAGE:-ghcr.io/goauthentik/server}:${AUTHENTIK_TAG:-2026.5.3}
    container_name: authentik-worker
`), 0644)
	_ = os.WriteFile(filepath.Join(authDir, ".env"), []byte("AUTHENTIK_TAG=2026.5.4\n"), 0644)

	refs, err := ParseComposeImageRefs(authDir)
	if err != nil {
		t.Fatalf("ParseComposeImageRefs(auth) failed: %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("expected deduplicated 1 image ref for auth stack, got %d", len(refs))
	}
	if refs[0].ImageRepo != "ghcr.io/goauthentik/server" || refs[0].Tag != "2026.5.4" {
		t.Fatalf("unexpected auth ref: %+v", refs[0])
	}

	// 2. services/llm with ${WEBUI_DOCKER_TAG-main}
	llmDir := filepath.Join(root, "llm")
	_ = os.MkdirAll(llmDir, 0755)
	_ = os.WriteFile(filepath.Join(llmDir, "docker-compose.yml"), []byte(`services:
  open-webui:
    image: ghcr.io/open-webui/open-webui:${WEBUI_DOCKER_TAG-main}
    container_name: open-webui
`), 0644)
	llmRefs, err := ParseComposeImageRefs(llmDir)
	if err != nil || len(llmRefs) != 1 {
		t.Fatalf("ParseComposeImageRefs(llm) failed: %v", err)
	}
	if llmRefs[0].Tag != "main" || !llmRefs[0].Floating {
		t.Fatalf("expected floating tag 'main', got %+v", llmRefs[0])
	}
}

func TestParseComposeImageRefs_ContainerNameEnvExpansion(t *testing.T) {
	dir := t.TempDir()
	compose := "services:\n  web:\n    image: nginx:1.25.0\n    container_name: ${APP_PREFIX:-nal}_web_1\n  worker:\n    image: alpine:3.19\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(compose), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_PREFIX=prod\n"), 0600); err != nil {
		t.Fatal(err)
	}
	refs, err := ParseComposeImageRefs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 compose refs, got %d", len(refs))
	}
	if refs[0].ServiceKey != "web" || refs[0].ContainerName != "prod_web_1" {
		t.Fatalf("expected expanded container_name 'prod_web_1', got %+v", refs[0])
	}
	if refs[1].ServiceKey != "worker" || refs[1].ContainerName != "worker" {
		t.Fatalf("expected omitted container_name to default to service key 'worker', got %+v", refs[1])
	}
}

func TestDockerScanner_GracefullyIgnoresStoppedOrMissingDocker(t *testing.T) {
	runner := &fakeRunner{
		handler: func(name string, args ...string) ([]byte, error) {
			if name == "docker" && len(args) > 0 && args[0] == "info" {
				return []byte("Cannot connect to the Docker daemon"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	ds := NewDockerScanner(t.TempDir(), nil, nil, runner, nil)
	items, err := ds.ScanDockerServices(context.Background())
	if err != nil || len(items) != 0 {
		t.Fatalf("expected graceful empty slice and nil error when Docker is stopped/uninstalled, got items=%v err=%v", items, err)
	}
}

func TestDockerScanner_InspectContainerDigest_ContainerAndImageFallback(t *testing.T) {
	ctx := context.Background()

	runner := &fakeRunner{
		handler: func(name string, args ...string) ([]byte, error) {
			cmdLine := name + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} running-ctr"):
				return []byte("\"sha256:imgid123\"\n"), nil
			case strings.Contains(cmdLine, "docker image inspect --format {{json .RepoDigests}} sha256:imgid123"):
				return []byte(`["ghcr.io/org/app@sha256:aaaa1111"]`), nil
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} missing-ctr"):
				return nil, errors.New("no such container")
			case strings.Contains(cmdLine, "docker image inspect --format {{json .RepoDigests}} ghcr.io/org/app:1.0.0"):
				return []byte(`["ghcr.io/org/app@sha256:bbbb2222"]`), nil
			default:
				return nil, errors.New("not found")
			}
		},
	}

	ds := NewDockerScanner(t.TempDir(), nil, nil, runner, nil)
	if got := ds.InspectContainerDigest(ctx, "running-ctr", "ghcr.io/org/app:1.0.0"); got != "sha256:aaaa1111" {
		t.Fatalf("expected container image digest 'sha256:aaaa1111', got %q", got)
	}
	if got := ds.InspectContainerDigest(ctx, "missing-ctr", "ghcr.io/org/app:1.0.0"); got != "sha256:bbbb2222" {
		t.Fatalf("expected fallback imageRef digest 'sha256:bbbb2222', got %q", got)
	}
}

func TestRegistryClient_CheckImageUpdates_PinnedAndLatest(t *testing.T) {
	client := NewRegistryClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			case strings.Contains(u, "token"):
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{"token":"tok"}`)),
					Header:     make(http.Header),
				}, nil
			case strings.HasSuffix(u, "/manifests/latest"):
				h := make(http.Header)
				h.Set("Docker-Content-Digest", "sha256:999999")
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Header:     h,
				}, nil
			case strings.Contains(u, "cloudflare/cloudflared/tags/list"):
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{"tags":["latest","2026.8.0","2026.10.2","2026.10.1"]}`)),
					Header:     make(http.Header),
				}, nil
			case strings.Contains(u, "library/postgres/tags/list"):
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{"tags":["16-alpine","16.4-alpine","16.6-alpine","17.2-alpine","16.6"]}`)),
					Header:     make(http.Header),
				}, nil
			case strings.Contains(u, "goauthentik/server/tags/list"):
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{"tags":["2026.8.7","2026.8.9"]}`)),
					Header:     make(http.Header),
				}, nil
			default:
				return &http.Response{
					StatusCode: 404,
					Body:       io.NopCloser(bytes.NewReader(nil)),
					Header:     make(http.Header),
				}, nil
			}
		}),
	})

	// 1. Floating latest with differing digest
	latestVer, tags, remDigest, outdated, err := client.CheckImageUpdates(context.Background(), "cloudflare/cloudflared:latest", "sha256:111111")
	if err != nil {
		t.Fatalf("CheckImageUpdates(cloudflared) error: %v", err)
	}
	if !outdated || remDigest != "sha256:999999" || latestVer != "2026.10.2" || len(tags) < 3 {
		t.Fatalf("unexpected cloudflared update result: latest=%s outdated=%v digest=%s tags=%v", latestVer, outdated, remDigest, tags)
	}

	// 2. Flavor-pinned postgres:16.4-alpine -> preserves -alpine suffix and does NOT inject unflavored 'latest'
	pgLatest, pgTags, _, pgOutdated, err := client.CheckImageUpdates(context.Background(), "docker.io/library/postgres:16.4-alpine", "sha256:222")
	if err != nil {
		t.Fatalf("CheckImageUpdates(postgres) error: %v", err)
	}
	if !pgOutdated || pgLatest != "16.6-alpine" {
		t.Fatalf("expected 16.6-alpine as same-major latest, got latest=%s outdated=%v tags=%v", pgLatest, pgOutdated, pgTags)
	}
	if containsTag(pgTags, "latest") {
		t.Fatalf("did not expect unflavored 'latest' for flavor-pinned postgres:16.4-alpine, got %v", pgTags)
	}
	if !containsTag(pgTags, "16.4-alpine") || !containsTag(pgTags, "16.6") || !containsTag(pgTags, "16-alpine") {
		t.Fatalf("expected all published variants to remain selectable, got %v", pgTags)
	}

	// 3. Unflavored pinned semver image includes 'latest' when HEAD /manifests/latest succeeds
	akLatest, akTags, _, akOutdated, err := client.CheckImageUpdates(context.Background(), "ghcr.io/goauthentik/server:2026.8.7", "sha256:333")
	if err != nil {
		t.Fatalf("CheckImageUpdates(authentik) error: %v", err)
	}
	if !akOutdated || akLatest != "2026.8.9" || !containsTag(akTags, "latest") || !containsTag(akTags, "2026.8.7") {
		t.Fatalf("expected authentik latest=2026.8.9 with 'latest' and current tag included, got latest=%s outdated=%v tags=%v", akLatest, akOutdated, akTags)
	}
}

func TestDockerScanner_InspectImageMetadata_OCILabelsLocalOnlyAndRepoMatch(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{
		handler: func(name string, args ...string) ([]byte, error) {
			cmdLine := name + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} matter-hub"):
				return []byte("\"sha256:img-matter\"\n"), nil
			case strings.Contains(cmdLine, "docker image inspect --format {{json .}} sha256:img-matter"):
				return []byte(`{
					"Id":"sha256:img-matter",
					"RepoDigests":["docker.io/other/repo@sha256:wrong","ghcr.io/riddix/home-assistant-matter-hub@sha256:rightdigest"],
					"Os":"linux",
					"Architecture":"arm64",
					"Config":{"Labels":{
						"org.opencontainers.image.source":"https://github.com/riddix/home-assistant-matter-hub.git",
						"org.opencontainers.image.version":"2.0.57"
					}}
				}`), nil
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} local-mcp"):
				return []byte("\"sha256:img-local\"\n"), nil
			case strings.Contains(cmdLine, "docker image inspect --format {{json .}} sha256:img-local"):
				return []byte(`{
					"Id":"sha256:img-local",
					"RepoTags":["nal-llm-mcp:latest"],
					"RepoDigests":[],
					"Config":{"Labels":{}}
				}`), nil
			default:
				return nil, errors.New("not found")
			}
		},
	}

	ds := NewDockerScanner(t.TempDir(), nil, nil, runner, nil)

	// 1. Pulls repo-matched digest and OCI source label (and does NOT misroute home-assistant-matter-hub to home-assistant/core)
	meta := ds.InspectImageMetadata(ctx, "matter-hub", "ghcr.io/riddix/home-assistant-matter-hub:2.0.57")
	if !meta.Found || meta.LocalOnly || meta.Digest != "sha256:rightdigest" || meta.OCIVersion != "2.0.57" {
		t.Fatalf("unexpected matter-hub metadata: %+v", meta)
	}
	if got := ResolveDockerReleaseNotesURL("ghcr.io/riddix/home-assistant-matter-hub", meta); got != "https://github.com/riddix/home-assistant-matter-hub/releases" {
		t.Fatalf("expected matter-hub releases URL, got %q", got)
	}
	if got := ReleaseNotesURLForImage("homeassistant/home-assistant"); got != "https://github.com/home-assistant/core/releases" {
		t.Fatalf("expected home-assistant/core releases URL, got %q", got)
	}

	// 2. Empty RepoDigests identifies locally built images and suppresses broken external URLs
	localMeta := ds.InspectImageMetadata(ctx, "local-mcp", "nal-llm-mcp:latest")
	if !localMeta.Found || !localMeta.LocalOnly || localMeta.Digest != "" {
		t.Fatalf("expected local-only image metadata, got %+v", localMeta)
	}
	if got := ResolveDockerReleaseNotesURL("nal-llm-mcp", localMeta); got != "" {
		t.Fatalf("expected empty release URL for local-only image, got %q", got)
	}

	// 3. Official Docker Hub images map to /_/<name> and -latest suffix is floating
	if got := ReleaseNotesURLForImage("redis"); got != "https://hub.docker.com/_/redis" {
		t.Fatalf("expected official Docker Hub URL for redis, got %q", got)
	}
	if !IsFloatingTag("main-latest") {
		t.Fatalf("expected 'main-latest' to be treated as floating tag")
	}
}

func TestRegistryClient_GHCRPaginationBeyondFivePagesAndTagSelection(t *testing.T) {
	ctx := context.Background()
	refreshed := false
	digestMatchHeadCalls := 0
	var seenRepoPaths []string

	client := NewRegistryClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			case strings.HasPrefix(u, "https://ghcr.io/token"):
				tok := "tok-initial"
				if refreshed {
					tok = "tok-refreshed"
				}
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{"token":"` + tok + `"}`)),
					Header:     make(http.Header),
				}, nil

			case req.Method == http.MethodHead && strings.Contains(u, "/v2/open-webui/open-webui/manifests/main"):
				h := make(http.Header)
				h.Set("Docker-Content-Digest", "sha256:newdigest")
				return &http.Response{StatusCode: 200, Body: http.NoBody, Header: h}, nil

			case req.Method == http.MethodHead && req.URL.Path == "/v2/open-webui/open-webui/manifests/v0.6.15":
				digestMatchHeadCalls++
				h := make(http.Header)
				h.Set("Docker-Content-Digest", "sha256:runningdigest")
				return &http.Response{StatusCode: 200, Body: http.NoBody, Header: h}, nil

			case req.Method == http.MethodHead && strings.Contains(u, "/v2/open-webui/open-webui/manifests/latest"):
				return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil

			case strings.Contains(u, "/v2/open-webui/open-webui/tags/list"):
				seenRepoPaths = append(seenRepoPaths, req.URL.Path)
				page := req.URL.Query().Get("last")
				if page == "page1" && req.Header.Get("Authorization") == "Bearer tok-initial" {
					refreshed = true
					h := make(http.Header)
					h.Set("WWW-Authenticate", `Bearer realm="https://ghcr.io/token",service="ghcr.io",scope="repository:open-webui/open-webui:pull"`)
					return &http.Response{StatusCode: 401, Body: http.NoBody, Header: h}, nil
				}
				pages := map[string]struct {
					tags []string
					next string
				}{
					"":      {tags: []string{"git-0001"}, next: "/v2/open-webui/open-webui/tags/list?last=page1&n=1000"},
					"page1": {tags: []string{"git-0002"}, next: "/v2/open-webui/open-webui/tags/list?last=page2&n=1000"},
					"page2": {tags: []string{"git-0003"}, next: "/v2/open-webui/open-webui/tags/list?last=page3&n=1000"},
					"page3": {tags: []string{"git-0004"}, next: "/v2/open-webui/open-webui/tags/list?last=page4&n=1000"},
					"page4": {tags: []string{"git-0005"}, next: "/v2/open-webui/open-webui/tags/list?last=page5&n=1000"},
					"page5": {tags: []string{"git-0006"}, next: "/v2/open-webui/open-webui/tags/list?last=page6&n=1000"},
					"page6": {tags: []string{"main", "v0.6.14", "v0.6.15", "v0.6.15-cuda", "v0.6.15-ollama", "v0.6.16-rc1", "v0.6.16-nightly"}, next: ""},
				}
				p, ok := pages[page]
				if !ok {
					return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
				}
				body, _ := json.Marshal(map[string][]string{"tags": p.tags})
				h := make(http.Header)
				if p.next != "" {
					h.Add("Link", `</v2/open-webui/open-webui/tags/list>; rel="first"`)
					h.Add("Link", fmt.Sprintf(`<%s>; rel="next"`, p.next))
				}
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewReader(body)),
					Header:     h,
				}, nil

			default:
				return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
			}
		}),
	})

	// Mixed-case GHCR repo path is normalized to lowercase, paginates past page 5, refreshes 401 token,
	// keeps prerelease and flavor variants selectable, and matches currentDigest to v0.6.15.
	res, err := client.CheckImageUpdatesDetailed(ctx, "ghcr.io/Open-WebUI/Open-WebUI:main", "sha256:runningdigest", true)
	if err != nil {
		t.Fatalf("CheckImageUpdatesDetailed failed: %v", err)
	}
	if !refreshed || len(seenRepoPaths) != 8 {
		t.Fatalf("expected 7 pages plus one auth retry, got %d", len(seenRepoPaths))
	}
	if !res.Outdated || res.LatestVersion != "v0.6.15" || res.ResolvedVersion != "v0.6.15" {
		t.Fatalf("unexpected GHCR detailed check result: %+v", res)
	}
	if digestMatchHeadCalls != 1 {
		t.Fatalf("expected 1 HEAD call to match v0.6.15 digest, got %d", digestMatchHeadCalls)
	}
	for _, tag := range []string{"v0.6.15-cuda", "v0.6.15-ollama", "v0.6.16-rc1", "v0.6.16-nightly"} {
		if !containsTag(res.AvailableTags, tag) {
			t.Fatalf("missing %q in floating tag candidates %v", tag, res.AvailableTags)
		}
	}
	if !containsTag(res.AvailableTags, "main") || !containsTag(res.AvailableTags, "v0.6.15") || !containsTag(res.AvailableTags, "v0.6.14") {
		t.Fatalf("expected main, v0.6.15, and v0.6.14 in AvailableTags, got %v", res.AvailableTags)
	}
}

func TestRegistryClient_FloatingTagMixedStableReleases(t *testing.T) {
	client := NewRegistryClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			case strings.Contains(u, "ghcr.io/token"):
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"token":"tok"}`)), Header: make(http.Header)}, nil
			case strings.Contains(u, "berriai/litellm/tags/list"):
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{"tags":["main-latest","v1.78.0","v1.79.0-stable","v1.80.0-stable","v1.80.1-rc.1","v1.80.1-nightly"]}`)),
					Header:     make(http.Header),
				}, nil
			default:
				return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
			}
		}),
	})

	latest, tags, _, _, err := client.CheckImageUpdates(context.Background(), "ghcr.io/berriai/litellm:main-latest", "")
	if err != nil {
		t.Fatalf("CheckImageUpdates failed: %v", err)
	}
	if latest != "v1.80.0-stable" {
		t.Fatalf("expected newest stable tag v1.80.0-stable, got %q (tags=%v)", latest, tags)
	}
	numeric, numericTags, _, _, err := client.CheckImageUpdates(context.Background(), "ghcr.io/berriai/litellm:1-latest", "")
	if err != nil || numeric != "v1.80.0-stable" || !containsTag(numericTags, "1-latest") {
		t.Errorf("numeric floating tag lost releases: latest=%s tags=%v err=%v", numeric, numericTags, err)
	}
	if !containsTag(tags, "v1.80.1-rc.1") || !containsTag(tags, "v1.80.1-nightly") {
		t.Fatalf("expected selectable prerelease tags, got %v", tags)
	}
}

func TestDockerScanner_ScanDockerServices_ResolvedVersionSources(t *testing.T) {
	servicesDir := t.TempDir()
	writeCompose := func(name, content string) {
		dir := filepath.Join(servicesDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeCompose("aigateway", "services:\n  aigateway:\n    image: ghcr.io/berriai/litellm:main-latest\n    container_name: aigateway\n")
	writeCompose("llm", "services:\n  open-webui:\n    image: ghcr.io/open-webui/open-webui:main\n    container_name: open-webui\n")
	writeCompose("tool", "services:\n  tool:\n    image: ghcr.io/org/tool:latest\n    container_name: tool\n")
	writeCompose("iot", "services:\n  matter-hub:\n    image: ghcr.io/riddix/home-assistant-matter-hub:2.0.57\n    container_name: matter-hub\n")

	runner := &fakeRunner{
		handler: func(name string, args ...string) ([]byte, error) {
			cmdLine := name + " " + strings.Join(args, " ")
			switch {
			case cmdLine == "docker info":
				return []byte("ok"), nil
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} aigateway"):
				return []byte(`"sha256:img-ai"`), nil
			case strings.Contains(cmdLine, "docker image inspect --format {{json .}} sha256:img-ai"):
				return []byte(`{"Id":"sha256:img-ai","RepoDigests":["ghcr.io/berriai/litellm@sha256:aidigest"],"Config":{"Labels":{"org.opencontainers.image.version":"main","org.label-schema.version":"1.80.0"}}}`), nil
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} open-webui"):
				return []byte(`"sha256:img-webui"`), nil
			case strings.Contains(cmdLine, "docker image inspect --format {{json .}} sha256:img-webui"):
				return []byte(`{"Id":"sha256:img-webui","RepoDigests":["ghcr.io/open-webui/open-webui@sha256:webuidigest"],"Config":{"Labels":{"org.opencontainers.image.version":"main"}}}`), nil
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} tool"):
				return []byte(`"sha256:img-tool"`), nil
			case strings.Contains(cmdLine, "docker image inspect --format {{json .}} sha256:img-tool"):
				return []byte(`{"Id":"sha256:img-tool","RepoTags":["ghcr.io/other/tool:9.8.7","ghcr.io/org/tool:latest","ghcr.io/org/tool:3.4.1-dev.2"],"RepoDigests":["ghcr.io/org/tool@sha256:tooldigest"],"Config":{"Labels":{"org.opencontainers.image.version":"a1b2c3d4e5f6"}}}`), nil
			case strings.Contains(cmdLine, "docker inspect --format {{json .Image}} matter-hub"):
				return []byte(`"sha256:img-matter"`), nil
			case strings.Contains(cmdLine, "docker image inspect --format {{json .}} sha256:img-matter"):
				return []byte(`{"Id":"sha256:img-matter","RepoDigests":["ghcr.io/riddix/home-assistant-matter-hub@sha256:matterdigest"],"Config":{"Labels":{"org.opencontainers.image.version":"v2.0.58"}}}`), nil
			default:
				return nil, errors.New("not found")
			}
		},
	}

	reg := NewRegistryClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			case strings.Contains(u, "ghcr.io/token"):
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"token":"tok"}`)), Header: make(http.Header)}, nil
			case req.URL.Host == "api.github.com" && req.URL.Path == "/orgs/berriai/packages/container/litellm/versions":
				return dateResponse(`[{"created_at":"2026-01-01T00:00:00Z","metadata":{"container":{"tags":["v1.80.0"]}}}]`), nil
			case strings.Contains(u, "berriai/litellm/tags/list"):
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tags":["main-latest","v1.80.0","v1.81.0"]}`)), Header: make(http.Header)}, nil
			case strings.Contains(u, "open-webui/open-webui/tags/list"):
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tags":["main","v0.6.15"]}`)), Header: make(http.Header)}, nil
			case req.Method == http.MethodHead && strings.Contains(u, "open-webui/open-webui/manifests/v0.6.15"):
				h := make(http.Header)
				h.Set("Docker-Content-Digest", "sha256:webuidigest")
				return &http.Response{StatusCode: 200, Body: http.NoBody, Header: h}, nil
			case strings.Contains(u, "org/tool/tags/list"):
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tags":["latest","3.4.1","3.5.0"]}`)), Header: make(http.Header)}, nil
			case strings.Contains(u, "riddix/home-assistant-matter-hub/tags/list"):
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tags":["2.0.56","2.0.57","2.0.58"]}`)), Header: make(http.Header)}, nil
			default:
				return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
			}
		}),
	})

	ds := NewDockerScanner(servicesDir, nil, nil, runner, reg)
	items, err := ds.ScanDockerServices(context.Background())
	if err != nil {
		t.Fatalf("ScanDockerServices failed: %v", err)
	}
	byName := make(map[string]string, len(items))
	for _, it := range items {
		if it.Name == "llm" && (it.CurrentVersion != "main" || !containsTag(it.AvailableTags, "main") || !containsTag(it.AvailableTags, "v0.6.15")) {
			t.Fatalf("expected configured tag and release option, got %+v", it)
		}
		if it.Name == "iot" && (strings.Join(it.DefaultTags, ",") != "2.0.58,2.0.57" || !containsTag(it.AvailableTags, "2.0.56")) {
			t.Fatalf("missing filtered or full menu: %+v", it)
		}
		if it.Name == "aigateway" && (len(it.AvailableTags) == 0 || it.AvailableTags[0] != "v1.80.0" || it.LatestVersion != "v1.81.0") {
			t.Fatalf("scan returned before sorting or changed the recommendation: %+v", it)
		}
		byName[it.Name] = it.ResolvedVersion
	}
	if byName["aigateway"] != "1.80.0" {
		t.Fatalf("expected aigateway OCI ResolvedVersion '1.80.0', got %q", byName["aigateway"])
	}
	if byName["llm"] != "v0.6.15" {
		t.Fatalf("expected llm digest-matched ResolvedVersion 'v0.6.15', got %q", byName["llm"])
	}
	if byName["tool"] != "3.4.1-dev.2" {
		t.Fatalf("expected tool RepoTags ResolvedVersion '3.4.1-dev.2', got %q", byName["tool"])
	}
	if ver, ok := byName["iot"]; !ok || ver != "" {
		t.Fatalf("expected pinned matter-hub to keep its configured version, got %q", byName["iot"])
	}
}

func TestGHCRDigestLookupBoundedAndScoped(t *testing.T) {
	for _, tc := range []struct {
		image      string
		wantChecks int
	}{
		{"ghcr.io/org/app:main", 5},
		{"ghcr.io/org/app:1.0.0", 0},
		{"quay.io/org/app:main", 0},
	} {
		t.Run(tc.image, func(t *testing.T) {
			checks := 0
			client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.URL.Path == "/token":
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"token":"public"}`))}, nil
				case strings.HasSuffix(req.URL.Path, "/tags/list"):
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tags":["main","1.0.0","1.0.1","1.0.2","1.0.3","1.0.4","1.0.5"]}`))}, nil
				case req.Method == http.MethodHead && strings.Contains(req.URL.Path, "/manifests/1.") && !strings.HasSuffix(req.URL.Path, "/manifests/1.0.0"):
					checks++
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Docker-Content-Digest": {"sha256:other"}}, Body: http.NoBody}, nil
			})})
			got, err := client.CheckImageUpdatesDetailed(context.Background(), tc.image, "sha256:local", true)
			if err != nil || got.ResolvedVersion != "" || checks != tc.wantChecks {
				t.Fatalf("unexpected digest resolution: %+v, %v, got %d release probes, want %d", got, err, checks, tc.wantChecks)
			}
		})
	}
}

func TestGHCRIgnoreNonVersionLabels(t *testing.T) {
	for _, value := range []string{"main", "build-123", "sha-abc12345", "sha256:abcdef1234", "refs/heads/release-1.2.3", "v1.2.3-latest"} {
		if isUsableResolvedVersion(value) {
			t.Errorf("unexpected release version %q", value)
		}
	}
}

func TestGHCRRepoDigestDoesNotUseAnotherImage(t *testing.T) {
	digests := []string{"ghcr.io/org/different@sha256:other"}
	if got := matchRepoDigest(digests, "ghcr.io/org/app:main"); got != "" {
		t.Errorf("used unrelated digest %q", got)
	}
	digests = append(digests, "ghcr.io/org/app@sha256:correct")
	if got := matchRepoDigest(digests, "ghcr.io/Org/App:main"); got != "sha256:correct" {
		t.Errorf("mixed-case repository matched %q", got)
	}
}

func TestRegistryIncompletePagination(t *testing.T) {
	client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/token":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"token":"public"}`))}, nil
		case req.Method == http.MethodHead:
			return &http.Response{StatusCode: 200, Header: http.Header{"Docker-Content-Digest": {"sha256:new"}}, Body: http.NoBody}, nil
		case req.URL.Query().Get("last") != "":
			return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
		default:
			return &http.Response{
				StatusCode: 200, Header: http.Header{"Link": {`<?last=v1.2.3>; rel="next"`}},
				Body: io.NopCloser(strings.NewReader(`{"tags":["v1.2.3"]}`)),
			}, nil
		}
	})})
	for _, repo := range []string{"ghcr.io/org/app", "org/app", "quay.io/org/app"} {
		for _, tag := range []string{"main", "v1.0.0"} {
			ref := repo + ":" + tag
			got, err := client.CheckImageUpdatesDetailed(context.Background(), ref, "sha256:old", false)
			if err != nil || got.Outdated != (tag == "main") || got.LatestVersion != tag || got.RemoteDigest != "sha256:new" || !containsTag(got.AvailableTags, "v1.2.3") {
				t.Errorf("%s: partial listing should only supply options and preserve digest status: %+v, %v", ref, got, err)
			}
		}
	}
}

func TestGHCRManualTagsIndependentOfUpdateRecommendation(t *testing.T) {
	tags := []string{"main", "dev", "rc", "v1.2.0", "v1.3.0", "v1.4.0-rc.1", "v1.4.0-dev.2",
		"v1.4.0-alpha", "v1.4.0-beta", "v1.4.0-preview", "v1.4.0-canary", "v1.4.0-nightly",
		"v1.4.0-experimental", "v1.4.0-slim", "v1.0.0-rc1", "v1.0.0.dev1"}
	body, err := json.Marshal(map[string][]string{"tags": append(tags, "dev", "v1.4.0-rc.1", "bad tag")})
	if err != nil {
		t.Fatal(err)
	}
	client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/token":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"token":"public"}`))}, nil
		case "/v2/org/app/tags/list":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
		case "/v2/org/app/manifests/v1.3.0":
			return &http.Response{StatusCode: 200, Header: http.Header{"Docker-Content-Digest": {"sha256:stable"}}, Body: http.NoBody}, nil
		case "/v2/org/app/manifests/v1.4.0-rc.1":
			return &http.Response{StatusCode: 200, Header: http.Header{"Docker-Content-Digest": {"sha256:running"}}, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
	})})
	stable, err := client.CheckImageUpdatesDetailed(context.Background(), "ghcr.io/org/app:main", "sha256:stable", true)
	if err != nil || stable.ResolvedVersion != "v1.3.0" {
		t.Errorf("newer preview builds crowded out the installed stable release: %+v, %v", stable, err)
	}
	for _, current := range []string{"main", "v1.2.0", "v1.4.0-rc.1", "dev"} {
		t.Run(current, func(t *testing.T) {
			got, err := client.CheckImageUpdatesDetailed(context.Background(), "ghcr.io/org/app:"+current, "sha256:running", true)
			if err != nil {
				t.Fatal(err)
			}
			for _, tag := range tags {
				if !containsTag(got.AvailableTags, tag) {
					t.Errorf("missing tag %s", tag)
				}
			}
			if len(got.AvailableTags) != len(tags) {
				t.Errorf("expected only unique valid tags: %v", got.AvailableTags)
			}
			if current == "v1.2.0" && (!got.Outdated || got.LatestVersion != "v1.3.0") {
				t.Errorf("stable recommendation changed: %+v", got)
			}
			if (current == "main" || current == "dev") && got.ResolvedVersion != "v1.4.0-rc.1" {
				t.Errorf("failed to match installed RC by digest: %+v", got)
			}
		})
	}
}

func TestRegistryManualTagsAcrossSources(t *testing.T) {
	for _, tc := range []struct{ image, host, path string }{
		{"postgres:latest", "registry-1.docker.io", "library/postgres"},
		{"docker.io/org/app:1.0.0", "registry-1.docker.io", "org/app"},
		{"lscr.io/linuxserver/app:dev", "lscr.io", "linuxserver/app"},
		{"quay.io/org/app:1.0.0", "quay.io", "org/app"},
		{"registry.example:5000/org/app:main", "registry.example:5000", "org/app"},
	} {
		t.Run(tc.image, func(t *testing.T) {
			pages := 0
			client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.URL.Path == "/token":
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"token":"public"}`))}, nil
				case req.Method == http.MethodHead:
					return &http.Response{StatusCode: 200, Header: http.Header{"Docker-Content-Digest": {"sha256:new"}}, Body: http.NoBody}, nil
				case req.URL.Host == "hub.docker.com", strings.HasPrefix(req.URL.Path, "/api/v1/"), strings.Contains(req.URL.Path, "/manifests/"):
					// Date metadata is optional. Its absence must not lose any tags.
					return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
				case req.URL.Host != tc.host || req.URL.Path != "/v2/"+tc.path+"/tags/list":
					t.Fatalf("unexpected registry URL: %s", req.URL)
				}
				pages++
				h := make(http.Header)
				body := `{"tags":["latest","main","1.0.0","1.0.1","1.0.2","1.0.3","1.0.4","1.0.5","1.0.6","1.0.7","1.0.8","1.0.9","1.0.10","1.0.11","1.0.12"]}`
				if pages < 6 {
					h.Set("Link", fmt.Sprintf(`<?page=%d>; rel="next"`, pages+1))
				} else {
					body = `{"tags":["1.1.0","1.2.0-rc.1","1.2.0-dev.2","nightly","rc","dev","dev","custom_build","bad tag"]}`
				}
				return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			latest, tags, _, outdated, err := client.CheckImageUpdates(context.Background(), tc.image, "sha256:old")
			if err != nil || pages != 6 || latest != "1.1.0" || !outdated {
				t.Fatalf("got %d pages, latest=%q outdated=%v err=%v", pages, latest, outdated, err)
			}
			if len(tags) != 22 {
				t.Fatalf("expected 22 unique valid tags across pages, got %v", tags)
			}
			for _, tag := range []string{"1.0.1", "1.2.0-rc.1", "1.2.0-dev.2", "nightly", "rc", "dev", "custom_build"} {
				if !containsTag(tags, tag) {
					t.Errorf("missing %q in %v", tag, tags)
				}
			}
		})
	}
}

func TestDockerScannerSlowDatesDoNotBlockDiscovery(t *testing.T) {
	root := t.TempDir()
	const images = 5 // More images than concurrent date lookups.
	for i := range images {
		dir := filepath.Join(root, fmt.Sprintf("app%d", i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		compose := fmt.Sprintf("services:\n  app:\n    image: registry.example/team/app%d:2.0\n", i)
		if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(compose), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Hold every manifest request until the final tag list has been read.
	discovered := make(chan struct{})
	listed := 0
	client := NewRegistryClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/tags/list"):
			listed++
			if listed == images {
				close(discovered)
			}
			return dateResponse(`{"tags":["1.0","2.0","3.0"]}`), nil
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/manifests/"):
			select {
			case <-discovered:
				return dateResponse(`{"annotations":{"org.opencontainers.image.created":"2026-01-01T00:00:00Z"}}`), nil
			case <-req.Context().Done():
				t.Error("metadata request expired before inventory finished")
				return nil, req.Context().Err()
			}
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	})})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	items, err := NewDockerScanner(root, nil, nil, nil, client).ScanDockerServices(ctx)
	if err != nil || ctx.Err() != nil || listed != images || len(items) != images {
		t.Fatalf("scanned %d images, %d tag lists, err=%v, context=%v", len(items), listed, err, ctx.Err())
	}
	for _, item := range items {
		if strings.Join(item.DefaultTags, ",") != "3.0,2.0" || len(item.AvailableTags) != 3 {
			t.Fatalf("incomplete targets for %s: %+v", item.Name, item)
		}
	}
}
