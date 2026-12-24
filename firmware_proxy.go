// Firmware release lookup and download proxy for the browser flasher.
//
// Direct browser fetches of GitHub release assets fail: the asset storage
// behind release-assets.githubusercontent.com sends no CORS headers. The
// server fetches the file itself and streams it back with its own CORS header.
//
//	/api/firmware-release
//	/api/firmware-proxy?repo=OWNER/REPO&asset=FILENAME
//
// Firmware lives in this repository, in the rolling release tagged
// firmware-latest. "releases/latest" cannot be used: that is the server's own
// release. Only the known firmware repositories are allowed, so this is not an
// open proxy.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	firmwareRepo       = "2E0LXY/Advanced-APRS-Go-server"
	firmwareRollingRef = "tags/firmware-latest"

	// TEMPORARY: the former firmware repositories. Their latest release is
	// used while firmware-latest, or an asset in it, does not exist yet.
	// Remove these, and everything that uses them, once both firmwares have
	// been released from this repository.
	firmwareOldTrackerRepo = "2E0LXY/2E0LXY-LoRa-APRS-Tracker"
	firmwareOldIGateRepo   = "2E0LXY/2E0LXY-LoRa-APRS-iGate"

	firmwareCacheTTL = time.Minute
)

var firmwareProxyHTTP = &http.Client{Timeout: 30 * time.Second}

// firmwareAPIBase is a variable so that tests can point it at a local server.
var firmwareAPIBase = "https://api.github.com"

var firmwareProxyAllowedRepos = map[string]bool{
	firmwareRepo:           true,
	firmwareOldTrackerRepo: true,
	firmwareOldIGateRepo:   true,
}

var errFirmwareMissing = errors.New("firmware release or asset not found")

type firmwareAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type firmwareRelease struct {
	TagName string          `json:"tag_name"`
	Assets  []firmwareAsset `json:"assets"`
}

func (r *firmwareRelease) asset(name string) (firmwareAsset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return firmwareAsset{}, false
}

// firmwareSource is one release that may hold a wanted asset.
type firmwareSource struct{ repo, ref string }

type firmwareCacheEntry struct {
	release *firmwareRelease // nil records a release that does not exist
	expires time.Time
}

// Release lookups are cached briefly to stay inside GitHub's unauthenticated
// rate limit, which is per server address.
var firmwareCache = struct {
	sync.Mutex
	entries map[firmwareSource]firmwareCacheEntry
}{entries: map[firmwareSource]firmwareCacheEntry{}}

func lookupFirmwareRelease(src firmwareSource) (*firmwareRelease, error) {
	firmwareCache.Lock()
	entry, ok := firmwareCache.entries[src]
	firmwareCache.Unlock()
	if ok && time.Now().Before(entry.expires) {
		if entry.release == nil {
			return nil, errFirmwareMissing
		}
		return entry.release, nil
	}

	req, err := http.NewRequest("GET", firmwareAPIBase+"/repos/"+src.repo+"/releases/"+src.ref, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "aprsnet.uk-firmware-proxy")
	resp, err := firmwareProxyHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("release lookup failed: %w", err)
	}
	defer resp.Body.Close()

	var release *firmwareRelease
	switch resp.StatusCode {
	case http.StatusOK:
		release = &firmwareRelease{}
		if err := json.NewDecoder(resp.Body).Decode(release); err != nil {
			return nil, fmt.Errorf("release parse failed: %w", err)
		}
	case http.StatusNotFound:
		// Cached as missing below.
	default:
		// A rate limit or outage must not look like "not published", or the
		// proxy would quietly hand out older firmware.
		return nil, fmt.Errorf("release lookup returned HTTP %d", resp.StatusCode)
	}

	firmwareCache.Lock()
	firmwareCache.entries[src] = firmwareCacheEntry{release, time.Now().Add(firmwareCacheTTL)}
	firmwareCache.Unlock()
	if release == nil {
		return nil, errFirmwareMissing
	}
	return release, nil
}

// firmwareOldRepoFor names the former repository that published an asset.
func firmwareOldRepoFor(asset string) string {
	switch {
	case strings.HasPrefix(asset, "2E0LXY-TDeck-Plus-"):
		return firmwareOldTrackerRepo
	case strings.HasPrefix(asset, "2E0LXY-Heltec-"), strings.HasPrefix(asset, "2E0LXY-LilyGO-"):
		return firmwareOldIGateRepo
	}
	return ""
}

// firmwareSources lists, in order of preference, where to look for an asset.
// A request naming a former repository (a cached page) is tried there first.
func firmwareSources(repo, asset string) []firmwareSource {
	rolling := firmwareSource{firmwareRepo, firmwareRollingRef}
	if repo != firmwareRepo {
		return []firmwareSource{{repo, "latest"}, rolling}
	}
	sources := []firmwareSource{rolling}
	if old := firmwareOldRepoFor(asset); old != "" {
		sources = append(sources, firmwareSource{old, "latest"})
	}
	return sources
}

// resolveFirmwareAsset returns the asset and the release that holds it.
func resolveFirmwareAsset(repo, name string) (firmwareAsset, *firmwareRelease, error) {
	for _, src := range firmwareSources(repo, name) {
		release, err := lookupFirmwareRelease(src)
		if errors.Is(err, errFirmwareMissing) {
			continue
		}
		if err != nil {
			return firmwareAsset{}, nil, err
		}
		if a, ok := release.asset(name); ok {
			return a, release, nil
		}
	}
	return firmwareAsset{}, nil, errFirmwareMissing
}

func firmwareVersionFile(asset string) string {
	if firmwareOldRepoFor(asset) == firmwareOldTrackerRepo {
		return "tracker-version.json"
	}
	return "igate-version.json"
}

// firmwareManifestVersion reads the version from a release's version file and
// returns "" if it cannot.
func firmwareManifestVersion(release *firmwareRelease, file string) string {
	a, ok := release.asset(file)
	if !ok {
		return ""
	}
	resp, err := firmwareProxyHTTP.Get(a.URL)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var manifest struct {
		Version string `json:"version"`
	}
	if resp.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&manifest) != nil ||
		manifest.Version == "" {
		return ""
	}
	return "v" + manifest.Version
}

type firmwareListing struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Version string `json:"version"`
}

// listFirmwareAssets merges the rolling release with the former repositories:
// an image comes from the rolling release if it is there.
func listFirmwareAssets() ([]firmwareListing, error) {
	list := []firmwareListing{}
	seen := map[string]bool{}

	release, err := lookupFirmwareRelease(firmwareSource{firmwareRepo, firmwareRollingRef})
	if err != nil && !errors.Is(err, errFirmwareMissing) {
		return nil, err
	}
	if release != nil {
		versions := map[string]string{}
		for _, a := range release.Assets {
			if !strings.HasSuffix(a.Name, ".bin") || firmwareOldRepoFor(a.Name) == "" {
				continue
			}
			file := firmwareVersionFile(a.Name)
			if _, ok := versions[file]; !ok {
				versions[file] = firmwareManifestVersion(release, file)
			}
			version := versions[file]
			if version == "" {
				version = release.TagName
			}
			list = append(list, firmwareListing{a.Name, a.Size, version})
			seen[a.Name] = true
		}
	}

	var oldErr error
	for _, repo := range []string{firmwareOldTrackerRepo, firmwareOldIGateRepo} {
		old, err := lookupFirmwareRelease(firmwareSource{repo, "latest"})
		if err != nil {
			if !errors.Is(err, errFirmwareMissing) {
				oldErr = err
			}
			continue
		}
		for _, a := range old.Assets {
			if strings.HasSuffix(a.Name, ".bin") && firmwareOldRepoFor(a.Name) == repo && !seen[a.Name] {
				list = append(list, firmwareListing{a.Name, a.Size, old.TagName})
			}
		}
	}
	if len(list) == 0 && oldErr != nil {
		return nil, oldErr
	}
	return list, nil
}

func firmwareError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func handleFirmwareRelease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	list, err := listFirmwareAssets()
	if err != nil {
		firmwareError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"assets": list})
}

func handleFirmwareProxy(w http.ResponseWriter, r *http.Request) {
	// Set for errors too: a device's update page reads this cross-origin.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	repo := r.URL.Query().Get("repo")
	name := r.URL.Query().Get("asset")
	if repo == "" || name == "" {
		firmwareError(w, http.StatusBadRequest, "repo and asset parameters required")
		return
	}
	if !firmwareProxyAllowedRepos[repo] {
		firmwareError(w, http.StatusForbidden, "repo not allowed")
		return
	}
	// Only our own release assets: firmware images and version files.
	versionFile := name == "tracker-version.json" || name == "igate-version.json"
	if strings.ContainsAny(name, "/\\\"\r\n") || (!versionFile && !strings.HasSuffix(name, ".bin")) {
		firmwareError(w, http.StatusBadRequest, "invalid asset name")
		return
	}

	asset, release, err := resolveFirmwareAsset(repo, name)
	if errors.Is(err, errFirmwareMissing) {
		firmwareError(w, http.StatusNotFound, "asset not found in any firmware release")
		return
	}
	if err != nil {
		firmwareError(w, http.StatusBadGateway, err.Error())
		return
	}

	req, err := http.NewRequest("GET", asset.URL, nil)
	if err != nil {
		firmwareError(w, http.StatusBadGateway, "asset download failed: "+err.Error())
		return
	}
	req.Header.Set("User-Agent", "aprsnet.uk-firmware-proxy")
	resp, err := firmwareProxyHTTP.Do(req)
	if err != nil {
		firmwareError(w, http.StatusBadGateway, "asset download failed: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		firmwareError(w, http.StatusBadGateway, fmt.Sprintf("asset fetch returned HTTP %d", resp.StatusCode))
		return
	}

	contentType := "application/octet-stream"
	if versionFile {
		contentType = "application/json"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
	// The rolling release replaces files in place, so trust the download's own
	// length rather than the cached release metadata.
	if resp.ContentLength > 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", resp.ContentLength))
	}
	w.Header().Set("X-Firmware-Version", release.TagName)
	io.Copy(w, resp.Body)
}
