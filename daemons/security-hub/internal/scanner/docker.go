package scanner

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jaewoook/security-hub/internal/models"
	"gopkg.in/yaml.v3"
)

type ComposeImageRef struct {
	ServiceName   string
	ServiceKey    string
	ContainerName string
	ComposePath   string
	EnvPath       string
	RawImage      string
	ImageRepo     string
	Tag           string
	Floating      bool
}

// DockerImageMetadata holds structured metadata decoded from `docker image inspect`.
type DockerImageMetadata struct {
	Found        bool
	LocalOnly    bool // True when image exists locally with empty RepoDigests (built locally, never pulled/pushed)
	Digest       string
	RepoTags     []string
	OCISource    string
	OCIURL       string
	OCIVersion   string
	OCIRevision  string
	OS           string
	Architecture string
}

type dockerImageInspectJSON struct {
	ID           string   `json:"Id"`
	RepoTags     []string `json:"RepoTags"`
	RepoDigests  []string `json:"RepoDigests"`
	OS           string   `json:"Os"`
	Architecture string   `json:"Architecture"`
	Variant      string   `json:"Variant"`
	Config       struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
}

var envDefaultRe = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)(?::-|-)?([^}]*)\}`)

func FindComposeFile(dir string) string {
	for _, name := range []string{"compose.yml", "compose.yaml", "docker-compose.yml", "docker-compose.yaml"} {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func LoadEnvMap(envPath string) map[string]string {
	m := make(map[string]string)
	f, err := os.Open(envPath)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.IndexByte(line, '='); idx > 0 {
			k := strings.TrimSpace(line[:idx])
			v := strings.Trim(strings.TrimSpace(line[idx+1:]), `"'`)
			m[k] = v
		}
	}
	return m
}

func ExpandEnvWithMap(raw string, env map[string]string) string {
	return envDefaultRe.ReplaceAllStringFunc(raw, func(match string) string {
		sub := envDefaultRe.FindStringSubmatch(match)
		if len(sub) < 3 {
			return match
		}
		varName := sub[1]
		defVal := sub[2]
		if v, ok := env[varName]; ok && v != "" {
			return v
		}
		return defVal
	})
}

func SplitImageRepoAndTag(expanded string) (string, string) {
	expanded = strings.Trim(strings.TrimSpace(expanded), `"'`)
	if idx := strings.Index(expanded, "@sha256:"); idx > 0 {
		expanded = expanded[:idx]
	}
	lastSlash := strings.LastIndexByte(expanded, '/')
	lastColon := strings.LastIndexByte(expanded, ':')
	if lastColon > lastSlash {
		return expanded[:lastColon], expanded[lastColon+1:]
	}
	return expanded, "latest"
}

// NormalizeDockerRepo splits an image repository string into canonical (domain, path)
// following Docker's official reference normalization rules (default domain "docker.io",
// default official namespace "library").
func NormalizeDockerRepo(imageRepo string) (domain, path string) {
	repo := strings.TrimSpace(imageRepo)
	if idx := strings.Index(repo, "@"); idx > 0 {
		repo = repo[:idx]
	}
	if slash := strings.IndexByte(repo, '/'); slash > 0 {
		first := repo[:slash]
		rest := repo[slash+1:]
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			lowerFirst := strings.ToLower(first)
			if lowerFirst == "index.docker.io" || lowerFirst == "registry-1.docker.io" || lowerFirst == "docker.io" {
				if !strings.Contains(rest, "/") {
					return "docker.io", "library/" + rest
				}
				return "docker.io", rest
			}
			return lowerFirst, rest
		}
		return "docker.io", repo
	}
	return "docker.io", "library/" + repo
}

func IsFloatingTag(tag string) bool {
	lower := strings.ToLower(strings.TrimSpace(tag))
	switch lower {
	case "latest", "main", "master", "edge", "stable", "nightly",
		"rc", "dev", "develop", "alpha", "beta", "pre", "preview", "canary", "snapshot", "experimental":
		return true
	}
	return strings.HasSuffix(lower, "-latest")
}

func ParseComposeImageRefs(composeDir string) ([]ComposeImageRef, error) {
	cPath := FindComposeFile(composeDir)
	if cPath == "" {
		return nil, fmt.Errorf("no compose file found in %s", composeDir)
	}
	envPath := filepath.Join(composeDir, ".env")
	envMap := LoadEnvMap(envPath)

	raw, err := os.ReadFile(cPath)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Services map[string]struct {
			Image         string `yaml:"image"`
			ContainerName string `yaml:"container_name"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}

	serviceName := filepath.Base(composeDir)
	seenRepo := make(map[string]bool)
	var keys []string
	for k := range parsed.Services {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var out []ComposeImageRef
	for _, k := range keys {
		svc := parsed.Services[k]
		if svc.Image == "" {
			continue
		}
		expanded := ExpandEnvWithMap(svc.Image, envMap)
		repo, tag := SplitImageRepoAndTag(expanded)
		// Deduplicate only when both resolved repo:tag AND raw image expression match
		dedupKey := repo + ":" + tag + "\x00" + svc.Image
		if seenRepo[dedupKey] {
			continue
		}
		seenRepo[dedupKey] = true

		cName := strings.TrimSpace(ExpandEnvWithMap(svc.ContainerName, envMap))
		if cName == "" {
			cName = k
		}
		out = append(out, ComposeImageRef{
			ServiceName:   serviceName,
			ServiceKey:    k,
			ContainerName: cName,
			ComposePath:   cPath,
			EnvPath:       envPath,
			RawImage:      svc.Image,
			ImageRepo:     repo,
			Tag:           tag,
			Floating:      IsFloatingTag(tag),
		})
	}
	return out, nil
}

type DockerScanner struct {
	servicesDir      string
	criticalServices map[string]bool
	statefulVolumes  map[string]string
	installedOnly    bool
	runner           CommandRunner
	registry         *RegistryClient
}

func NewDockerScanner(servicesDir string, critical []string, stateful map[string]string, runner CommandRunner, reg *RegistryClient) *DockerScanner {
	critMap := make(map[string]bool, len(critical))
	for _, c := range critical {
		critMap[c] = true
	}
	return &DockerScanner{
		servicesDir:      servicesDir,
		criticalServices: critMap,
		statefulVolumes:  stateful,
		runner:           runner,
		registry:         reg,
	}
}

// SetInstalledOnly controls whether ScanDockerServices restricts scanning to
// Compose services that have a container present on this host (`docker ps -a`).
func (d *DockerScanner) SetInstalledOnly(v bool) {
	d.installedOnly = v
}

type hostContainerIndex struct {
	names          map[string]bool
	composeTargets map[string]bool
}

func canonicalDirPaths(dir string) []string {
	cleaned := filepath.Clean(dir)
	var paths []string
	add := func(p string) {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." {
			return
		}
		for _, existing := range paths {
			if existing == p {
				return
			}
		}
		paths = append(paths, p)
	}
	add(cleaned)
	if abs, err := filepath.Abs(cleaned); err == nil {
		add(abs)
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			add(resolved)
		}
	}
	return paths
}

func (idx *hostContainerIndex) hasRef(composeDir string, ref ComposeImageRef) bool {
	if idx == nil {
		return true
	}
	if ref.ContainerName != "" && idx.names[ref.ContainerName] {
		return true
	}
	if ref.ServiceKey != "" {
		for _, dir := range canonicalDirPaths(composeDir) {
			if idx.composeTargets[dir+"\x00"+ref.ServiceKey] {
				return true
			}
		}
	}
	return false
}

func (d *DockerScanner) listHostContainers(ctx context.Context) (*hostContainerIndex, error) {
	if d.runner == nil {
		return nil, nil
	}
	out, err := d.runner.Run(ctx, "docker", "ps", "-a", "--format", `{{.Names}}	{{.Label "com.docker.compose.project.working_dir"}}	{{.Label "com.docker.compose.service"}}`)
	if err != nil {
		return nil, fmt.Errorf("docker ps -a failed: %w", err)
	}
	idx := &hostContainerIndex{
		names:          make(map[string]bool),
		composeTargets: make(map[string]bool),
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) > 0 {
			for _, rawName := range strings.Split(parts[0], ",") {
				name := strings.TrimPrefix(strings.TrimSpace(rawName), "/")
				if name != "" {
					idx.names[name] = true
				}
			}
		}
		if len(parts) >= 3 {
			workDir := strings.TrimSpace(parts[1])
			svcKey := strings.TrimSpace(parts[2])
			if workDir != "" && svcKey != "" {
				for _, dir := range canonicalDirPaths(workDir) {
					idx.composeTargets[dir+"\x00"+svcKey] = true
				}
			}
		}
	}
	return idx, nil
}

func matchRepoDigest(digests []string, imageRef string) string {
	if len(digests) == 0 {
		return ""
	}
	repoPart, _ := SplitImageRepoAndTag(imageRef)
	wantDomain, wantPath := NormalizeDockerRepo(repoPart)

	fallback := ""
	for _, d := range digests {
		atIdx := strings.Index(d, "@sha256:")
		if atIdx < 0 {
			if idx := strings.Index(d, "sha256:"); idx >= 0 && fallback == "" {
				fallback = d[idx:]
			}
			continue
		}
		digestVal := d[atIdx+1:]
		// GHCR update checks compare manifests for this repository only.
		if fallback == "" && wantDomain != "ghcr.io" {
			fallback = digestVal
		}
		gotDomain, gotPath := NormalizeDockerRepo(d[:atIdx])
		if gotDomain == wantDomain && (gotPath == wantPath || (wantDomain == "ghcr.io" && strings.EqualFold(gotPath, wantPath))) {
			return digestVal
		}
	}
	return fallback
}

func (d *DockerScanner) inspectImageRepoDigest(ctx context.Context, target, imageRef string) string {
	dOut, err := d.runner.Run(ctx, "docker", "image", "inspect", "--format", "{{json .RepoDigests}}", target)
	if err != nil {
		return ""
	}
	var digests []string
	if json.Unmarshal(dOut, &digests) != nil || len(digests) == 0 {
		return ""
	}
	return matchRepoDigest(digests, imageRef)
}

// Accept dotted release numbers with optional prerelease/build metadata.
// Branch names and revision IDs must never be used for OSV or EoL checks.
var resolvedVersionRE = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+)+([-+][a-zA-Z0-9._+-]+)?$`)

func isUsableResolvedVersion(ver string) bool {
	return len(ver) <= 128 && resolvedVersionRE.MatchString(ver) && !IsFloatingTag(ver)
}

func effectiveScanVersion(item models.ManagedItem) string {
	if item.TargetType != models.TargetDocker || !IsFloatingTag(item.CurrentVersion) {
		return item.CurrentVersion
	}
	if isUsableResolvedVersion(item.ResolvedVersion) {
		return item.ResolvedVersion
	}
	// Do not let upstream version cleanup turn e.g. "release-latest" into "release".
	return ""
}

func resolveLocalImageVersion(meta DockerImageMetadata, imageRepo string) string {
	if isUsableResolvedVersion(meta.OCIVersion) {
		return meta.OCIVersion
	}
	var tags []string
	for _, ref := range meta.RepoTags {
		repo, tag := SplitImageRepoAndTag(ref)
		if strings.EqualFold(repo, imageRepo) && isUsableResolvedVersion(tag) {
			tags = append(tags, tag)
		}
	}
	if versions, _ := splitRegistryTags(tags); len(versions) > 0 {
		return versions[0].raw
	}
	return ""
}

func (d *DockerScanner) inspectImageFull(ctx context.Context, target, imageRef string) (DockerImageMetadata, bool) {
	raw, err := d.runner.Run(ctx, "docker", "image", "inspect", "--format", "{{json .}}", target)
	if err != nil {
		return DockerImageMetadata{}, false
	}
	var info dockerImageInspectJSON
	if json.Unmarshal(raw, &info) != nil {
		return DockerImageMetadata{}, false
	}
	labels := info.Config.Labels
	ociURL := strings.TrimSpace(labels["org.opencontainers.image.url"])
	if ociURL == "" {
		ociURL = strings.TrimSpace(labels["org.opencontainers.image.documentation"])
	}
	ociVersion := strings.TrimSpace(labels["org.opencontainers.image.version"])
	if !isUsableResolvedVersion(ociVersion) {
		for _, key := range []string{"org.label-schema.version", "version"} {
			if fallback := strings.TrimSpace(labels[key]); isUsableResolvedVersion(fallback) {
				ociVersion = fallback
				break
			}
		}
	}
	return DockerImageMetadata{
		Found:        true,
		LocalOnly:    len(info.RepoDigests) == 0,
		Digest:       matchRepoDigest(info.RepoDigests, imageRef),
		RepoTags:     info.RepoTags,
		OCISource:    strings.TrimSpace(labels["org.opencontainers.image.source"]),
		OCIURL:       ociURL,
		OCIVersion:   ociVersion,
		OCIRevision:  strings.TrimSpace(labels["org.opencontainers.image.revision"]),
		OS:           info.OS,
		Architecture: info.Architecture,
	}, true
}

// InspectImageMetadata resolves the running container's actual image (or compose imageRef fallback)
// and decodes structured Docker ImageInspect metadata including RepoDigests and OCI labels.
func (d *DockerScanner) InspectImageMetadata(ctx context.Context, containerName, imageRef string) DockerImageMetadata {
	if d.runner == nil {
		return DockerImageMetadata{}
	}
	var targets []string
	if containerName != "" {
		if out, err := d.runner.Run(ctx, "docker", "inspect", "--format", "{{json .Image}}", containerName); err == nil {
			if imgID := strings.Trim(strings.TrimSpace(string(out)), `"`); imgID != "" {
				targets = append(targets, imgID)
			}
		}
	}
	if imageRef != "" {
		targets = append(targets, imageRef)
	}
	for _, target := range targets {
		if meta, ok := d.inspectImageFull(ctx, target, imageRef); ok {
			return meta
		}
		if dig := d.inspectImageRepoDigest(ctx, target, imageRef); dig != "" {
			return DockerImageMetadata{
				Found:  true,
				Digest: dig,
			}
		}
	}
	return DockerImageMetadata{}
}

func (d *DockerScanner) InspectContainerDigest(ctx context.Context, containerName, imageRef string) string {
	return d.InspectImageMetadata(ctx, containerName, imageRef).Digest
}

func normalizeGitHubReleasesURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return ""
	}
	if !strings.EqualFold(u.Hostname(), "github.com") {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	repoName := strings.TrimSuffix(parts[1], ".git")
	if repoName == "" {
		return ""
	}
	return fmt.Sprintf("https://github.com/%s/%s/releases", parts[0], repoName)
}

func isSafeHTTPSOrHTTP(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") || strings.EqualFold(u.Scheme, "http")
}

// ResolveDockerReleaseNotesURL determines the best release notes URL for a Docker image,
// respecting local-only builds, curated upstream mappings, and OCI image metadata labels.
func ResolveDockerReleaseNotesURL(imageRepo string, meta DockerImageMetadata) string {
	if meta.LocalOnly {
		return ""
	}

	domain, path := NormalizeDockerRepo(imageRepo)
	pathLower := strings.ToLower(path)

	// 1. Curated mappings where image repo differs from upstream release host/path
	switch pathLower {
	case "cloudflare/cloudflared":
		return "https://github.com/cloudflare/cloudflared/releases"
	case "goauthentik/server":
		return "https://github.com/goauthentik/authentik/releases"
	case "homeassistant/home-assistant":
		return "https://github.com/home-assistant/core/releases"
	case "library/postgres":
		return "https://www.postgresql.org/docs/release/"
	case "portainer/portainer", "portainer/portainer-ee", "portainer/portainer-ce", "portainer/agent":
		return "https://github.com/portainer/portainer/releases"
	case "jc21/nginx-proxy-manager":
		return "https://github.com/NginxProxyManager/nginx-proxy-manager/releases"
	case "open-webui/open-webui":
		return "https://github.com/open-webui/open-webui/releases"
	}

	// 2. Authoritative OCI image labels baked into the installed image
	if meta.OCISource != "" {
		if gh := normalizeGitHubReleasesURL(meta.OCISource); gh != "" {
			return gh
		}
		if isSafeHTTPSOrHTTP(meta.OCISource) {
			return meta.OCISource
		}
	}
	if meta.OCIURL != "" && isSafeHTTPSOrHTTP(meta.OCIURL) {
		if gh := normalizeGitHubReleasesURL(meta.OCIURL); gh != "" {
			return gh
		}
		return meta.OCIURL
	}

	// 3. Heuristic fallback based on normalized registry domain and repository path
	if strings.HasPrefix(path, "library/") {
		officialName := strings.TrimPrefix(path, "library/")
		return "https://hub.docker.com/_/" + officialName
	}
	if (domain == "ghcr.io" || domain == "lscr.io" || domain == "docker.io") && strings.Count(path, "/") == 1 {
		return "https://github.com/" + path + "/releases"
	}
	return "https://hub.docker.com/r/" + path
}

func ReleaseNotesURLForImage(repo string) string {
	return ResolveDockerReleaseNotesURL(repo, DockerImageMetadata{})
}

func (d *DockerScanner) ScanDockerServices(ctx context.Context) ([]models.ManagedItem, error) {
	if d.runner != nil {
		if _, err := d.runner.Run(ctx, "docker", "info"); err != nil {
			// Gracefully ignore Docker when daemon is stopped or not installed on this host (e.g., Atlas)
			return nil, nil
		}
	}
	var hostContainers *hostContainerIndex
	if d.installedOnly && d.runner != nil {
		idx, err := d.listHostContainers(ctx)
		if err != nil {
			return nil, err
		}
		hostContainers = idx
	}
	entries, err := os.ReadDir(d.servicesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	// Queue optional metadata work without blocking inventory on a full
	// worker pool. Each result belongs to one item in the completed slice.
	dateCtx, cancelDates := context.WithCancel(ctx)
	defer cancelDates()
	pending := make(map[int]<-chan []string)
	slots := make(chan struct{}, 3)
	scheduleDates := func(index int, prepare func(context.Context) []string) {
		result := make(chan []string, 1)
		pending[index] = result
		go func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-dateCtx.Done():
				// Still filter comparable versions without network access.
			}
			result <- prepare(dateCtx)
		}()
	}

	var items []models.ManagedItem
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		dir := filepath.Join(d.servicesDir, ent.Name())
		refs, err := ParseComposeImageRefs(dir)
		if err != nil || len(refs) == 0 {
			continue
		}
		for _, ref := range refs {
			if hostContainers != nil && !hostContainers.hasRef(dir, ref) {
				continue
			}
			fullImage := ref.ImageRepo + ":" + ref.Tag
			meta := d.InspectImageMetadata(ctx, ref.ContainerName, fullImage)
			curDigest := meta.Digest
			var resolvedVer string
			domain, _ := NormalizeDockerRepo(ref.ImageRepo)
			if ref.Floating && domain == "ghcr.io" {
				resolvedVer = resolveLocalImageVersion(meta, ref.ImageRepo)
			}
			latestVer := ref.Tag
			var availTags []string
			var remDigest string
			var outdated bool
			if d.registry != nil && !meta.LocalOnly {
				needDigestResolve := resolvedVer == "" && curDigest != ""
				if check, prepare, err := d.registry.checkImageUpdates(ctx, fullImage, curDigest, needDigestResolve); err == nil {
					if prepare != nil {
						scheduleDates(len(items), prepare)
					}
					latestVer = check.LatestVersion
					availTags = check.AvailableTags
					remDigest = check.RemoteDigest
					outdated = check.Outdated
					if check.ResolvedVersion != "" {
						resolvedVer = check.ResolvedVersion
					}
				}
			}
			displayName := ref.ServiceName
			if len(refs) > 1 {
				displayName = fmt.Sprintf("%s/%s", ref.ServiceName, ref.ServiceKey)
			}
			_, stateful := d.statefulVolumes[ref.ServiceName]
			items = append(items, models.ManagedItem{
				TargetType:      models.TargetDocker,
				Name:            displayName,
				ServiceKey:      ref.ServiceKey,
				ImageRef:        fullImage,
				CurrentVersion:  ref.Tag,
				ResolvedVersion: resolvedVer,
				CurrentDigest:   curDigest,
				LatestVersion:   latestVer,
				RemoteDigest:    remDigest,
				AvailableTags:   availTags,
				Outdated:        outdated,
				CriticalPath:    d.criticalServices[ref.ServiceName],
				Stateful:        stateful,
				ReleaseNotesURL: ResolveDockerReleaseNotesURL(ref.ImageRepo, meta),
				EoL:             models.EoLInfo{Status: models.EoLUnknown},
				LastCheckedAt:   time.Now().UTC(),
			})
		}
	}
	// Give remaining lookups one shared grace period, not one per image.
	timer := time.AfterFunc(tagDateTimeout, cancelDates)
	defer timer.Stop()
	for index, result := range pending {
		items[index].DefaultTags = <-result
	}
	return items, nil
}
