package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

const (
	testTrackerBin = "2E0LXY-TDeck-Plus-full-flash.bin"
	testIGateBin   = "2E0LXY-Heltec-V4-full-flash.bin"
)

// fakeGitHub serves the release API and asset downloads. Releases are keyed by
// "OWNER/REPO/releases/REF" and map asset names to contents.
type fakeGitHub struct {
	releases map[string]map[string]string
	status   map[string]int
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	fake := &fakeGitHub{releases: map[string]map[string]string{}, status: map[string]int{}}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key, ok := strings.CutPrefix(r.URL.Path, "/repos/"); ok {
			if code := fake.status[key]; code != 0 {
				w.WriteHeader(code)
				return
			}
			assets, ok := fake.releases[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			release := firmwareRelease{TagName: "v9.9.9"}
			if strings.HasSuffix(key, firmwareRollingRef) {
				release.TagName = "firmware-latest"
			}
			for name, body := range assets {
				release.Assets = append(release.Assets, firmwareAsset{
					Name: name, Size: int64(len(body)),
					URL: server.URL + "/download/" + name + "?release=" + key,
				})
			}
			json.NewEncoder(w).Encode(release)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/download/")
		body := fake.releases[r.URL.Query().Get("release")][name]
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		io.WriteString(w, body)
	}))
	oldBase := firmwareAPIBase
	firmwareAPIBase = server.URL
	resetFirmwareCache()
	t.Cleanup(func() {
		server.Close()
		firmwareAPIBase = oldBase
		resetFirmwareCache()
	})
	return fake
}

func resetFirmwareCache() {
	firmwareCache.Lock()
	clear(firmwareCache.entries)
	firmwareCache.Unlock()
}

func (f *fakeGitHub) set(repo, ref string, assets map[string]string) {
	f.releases[repo+"/releases/"+ref] = assets
}

func proxyGet(repo, asset string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/firmware-proxy?repo="+repo+"&asset="+asset, nil)
	handleFirmwareProxy(w, r)
	return w
}

func expectBody(t *testing.T, w *httptest.ResponseRecorder, body string) {
	t.Helper()
	if w.Code != 200 || w.Body.String() != body {
		t.Fatalf("got HTTP %d %q, want 200 %q", w.Code, w.Body.String(), body)
	}
	if got := w.Header().Get("Content-Length"); got != strconv.Itoa(len(body)) {
		t.Fatalf("Content-Length %q, want %d", got, len(body))
	}
}

func TestFirmwareProxyUsesRollingReleaseNotServerLatest(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.set(firmwareRepo, "latest", map[string]string{testTrackerBin: "server release"})
	gh.set(firmwareRepo, firmwareRollingRef, map[string]string{testTrackerBin: "rolling"})
	gh.set(firmwareOldTrackerRepo, "latest", map[string]string{testTrackerBin: "old"})
	expectBody(t, proxyGet(firmwareRepo, testTrackerBin), "rolling")
}

func TestFirmwareProxyFallsBackToOldRepo(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.set(firmwareOldTrackerRepo, "latest", map[string]string{testTrackerBin: "old tracker"})
	gh.set(firmwareOldIGateRepo, "latest", map[string]string{testIGateBin: "old igate"})

	// No firmware-latest release at all.
	expectBody(t, proxyGet(firmwareRepo, testTrackerBin), "old tracker")
	expectBody(t, proxyGet(firmwareRepo, testIGateBin), "old igate")

	// A tracker-only release: the iGate asset still comes from its old repo.
	resetFirmwareCache()
	gh.set(firmwareRepo, firmwareRollingRef, map[string]string{testTrackerBin: "new tracker"})
	expectBody(t, proxyGet(firmwareRepo, testTrackerBin), "new tracker")
	expectBody(t, proxyGet(firmwareRepo, testIGateBin), "old igate")
}

func TestFirmwareProxyOldRepoValues(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.set(firmwareOldIGateRepo, "latest", map[string]string{testIGateBin: "old"})
	gh.set(firmwareRepo, firmwareRollingRef, map[string]string{testIGateBin: "new"})
	expectBody(t, proxyGet(firmwareOldIGateRepo, testIGateBin), "old")

	// Old repo deleted.
	resetFirmwareCache()
	delete(gh.releases, firmwareOldIGateRepo+"/releases/latest")
	expectBody(t, proxyGet(firmwareOldIGateRepo, testIGateBin), "new")
}

func TestFirmwareProxyErrors(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.set(firmwareOldTrackerRepo, "latest", map[string]string{testTrackerBin: "old"})
	for _, tc := range []struct {
		repo, asset string
		code        int
	}{
		{"evil/repo", testTrackerBin, 403},
		{firmwareRepo, "../x.bin", 400},
		{firmwareRepo, "members.json", 400},
		{firmwareRepo, "tracker-version.json", 404},
		{firmwareRepo, "other.bin", 404},
		{firmwareRepo, "", 400},
	} {
		w := proxyGet(tc.repo, tc.asset)
		if w.Code != tc.code {
			t.Errorf("repo %q asset %q: HTTP %d, want %d", tc.repo, tc.asset, w.Code, tc.code)
		}
		if w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("repo %q asset %q: no CORS header", tc.repo, tc.asset)
		}
	}

	// A rate limit must not silently serve the older firmware.
	resetFirmwareCache()
	gh.status[firmwareRepo+"/releases/"+firmwareRollingRef] = 403
	if w := proxyGet(firmwareRepo, testTrackerBin); w.Code != 502 {
		t.Fatalf("rate limited: HTTP %d, want 502", w.Code)
	}
}

func TestFirmwareProxyServesVersionFile(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.set(firmwareRepo, firmwareRollingRef, map[string]string{"igate-version.json": `{"version":"1.4.0"}`})
	w := proxyGet(firmwareRepo, "igate-version.json")
	expectBody(t, w, `{"version":"1.4.0"}`)
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type %q", got)
	}
}

func listedVersions(t *testing.T) map[string]string {
	t.Helper()
	resetFirmwareCache()
	w := httptest.NewRecorder()
	handleFirmwareRelease(w, httptest.NewRequest("GET", "/api/firmware-release", nil))
	if w.Code != 200 {
		t.Fatalf("HTTP %d %s", w.Code, w.Body)
	}
	var out struct{ Assets []firmwareListing }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	versions := map[string]string{}
	for _, a := range out.Assets {
		if _, dup := versions[a.Name]; dup {
			t.Fatalf("%s listed twice", a.Name)
		}
		versions[a.Name] = a.Version
	}
	return versions
}

func TestFirmwareReleaseListMergesFallback(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.set(firmwareOldTrackerRepo, "latest", map[string]string{testTrackerBin: "a", testTrackerBin + ".minisig": "s"})
	gh.set(firmwareOldIGateRepo, "latest", map[string]string{testIGateBin: "b"})

	got := listedVersions(t)
	if len(got) != 2 || got[testTrackerBin] != "v9.9.9" || got[testIGateBin] != "v9.9.9" {
		t.Fatalf("fallback list: %v", got)
	}

	gh.set(firmwareRepo, firmwareRollingRef, map[string]string{
		testTrackerBin:                "new",
		testTrackerBin + ".minisig":   "s",
		"tracker-version.json":        `{"version":"1.7.1"}`,
		"2E0LXY-unrelated-server.bin": "x",
	})
	got = listedVersions(t)
	if len(got) != 2 || got[testTrackerBin] != "v1.7.1" || got[testIGateBin] != "v9.9.9" {
		t.Fatalf("merged list: %v", got)
	}

	// Old repos deleted.
	gh.releases = map[string]map[string]string{
		firmwareRepo + "/releases/" + firmwareRollingRef: {testIGateBin: "n", "igate-version.json": `{"version":"1.4.0"}`},
	}
	got = listedVersions(t)
	if len(got) != 1 || got[testIGateBin] != "v1.4.0" {
		t.Fatalf("new only: %v", got)
	}
}
