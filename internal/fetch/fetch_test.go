package fetch

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestFindHashFormats(t *testing.T) {
	h := strings.Repeat("ab", 32)
	cases := map[string]string{
		"xmrig":  h + "  xmrig-6.22.2-msvc-win64.zip\n" + strings.Repeat("cd", 32) + "  other.zip\n",
		"p2pool": "-----BEGIN PGP SIGNED MESSAGE-----\nName:   other.zip\nSHA256: " + strings.Repeat("CD", 32) + "\n\nName:   xmrig-6.22.2-msvc-win64.zip\nSize:   123\nSHA256: " + strings.ToUpper(h) + "\n",
		"monero": "## CLI\n" + h + "  xmrig-6.22.2-msvc-win64.zip\n",
	}
	for name, sums := range cases {
		got, err := FindHash(sums, "xmrig-6.22.2-msvc-win64.zip")
		if err != nil || got != h {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	if _, err := FindHash("nothing here", "a.zip"); err == nil {
		t.Error("expected error when no hash")
	}
	// A "Name:" block without its own hash must not borrow the next block's.
	if _, err := FindHash("Name: a.zip\nSize: 1\nName: b.zip\nSHA256: "+h+"\n", "a.zip"); err == nil {
		t.Error("borrowed a neighbour's hash")
	}
}

func TestZipSlipRefused(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../evil.txt")
	w.Write([]byte("x"))
	zw.Close()
	dir := t.TempDir()
	p := filepath.Join(dir, "a.zip")
	os.WriteFile(p, buf.Bytes(), 0o644)
	if err := Extract(p, "a.zip", filepath.Join(dir, "out")); err == nil {
		t.Fatal("expected unsafe path error")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); err == nil {
		t.Fatal("file escaped")
	}
}

func tgz(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for n, c := range files {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(c)), Typeflag: tar.TypeReg})
		tw.Write([]byte(c))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestEnsureFromGitHub(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("asset names below are for unix")
	}
	asset := map[string]string{"linux": "xmrig-9.9.9-linux-static-x64.tar.gz", "darwin": "xmrig-9.9.9-macos-" + map[string]string{"arm64": "arm64", "amd64": "x64"}[runtime.GOARCH] + ".tar.gz"}[runtime.GOOS]
	archive := tgz(t, map[string]string{"xmrig-9.9.9/xmrig": "#!/bin/sh\necho fake\n"})
	sum := sha256.Sum256(archive)
	tamper := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/xmrig/xmrig/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v9.9.9","assets":[{"name":"%s","browser_download_url":"%s/dl/%s"},{"name":"SHA256SUMS","browser_download_url":"%s/dl/SHA256SUMS"}]}`, asset, srv.URL, asset, srv.URL)
		case "/dl/" + asset:
			// Like GitHub: the real file lives at a storage URL named by a random ID.
			http.Redirect(w, r, srv.URL+"/storage/b125f19a-0f62-414d-8622-f6dce4a1f3ea?sig=x", http.StatusFound)
		case "/storage/b125f19a-0f62-414d-8622-f6dce4a1f3ea":
			b := archive
			if tamper {
				b = append(append([]byte{}, archive...), 0)
			}
			w.Write(b)
		case "/dl/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	GitHubAPI = srv.URL
	AllowAnyHost = true
	defer func() { AllowAnyHost = false }()
	logf := func(string, ...any) {}

	tamper = true
	if _, err := Ensure(t.TempDir(), XMRig, logf); err == nil || !strings.Contains(err.Error(), "CHECKSUM MISMATCH") {
		t.Fatalf("tampered download accepted: %v", err)
	}
	tamper = false
	dir := t.TempDir()
	p, err := Ensure(dir, XMRig, logf)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), "fake") {
		t.Fatal("wrong file installed")
	}
	if p2, _ := Ensure(dir, XMRig, logf); p2 != p {
		t.Fatal("second Ensure should reuse the install")
	}
	if got := Installed(dir, XMRig); got != asset {
		t.Fatalf("Installed = %q, want %q", got, asset)
	}
	if latest, err := Latest(XMRig); err != nil || latest != asset {
		t.Fatalf("Latest = %q, %v", latest, err)
	}
	// A failed reinstall must leave the working copy in place.
	tamper = true
	if _, err := Install(dir, XMRig, logf); err == nil {
		t.Fatal("tampered reinstall accepted")
	}
	if Find(dir, XMRig) != p {
		t.Fatal("working copy was lost after a failed update")
	}
}

func TestOfficialHostsOnly(t *testing.T) {
	for _, u := range []string{"http://github.com/x", "https://evil.example/x", "https://github.com.evil.example/x"} {
		if _, err := getText(u); err == nil || !strings.Contains(err.Error(), "not an official") {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestUnpackLimit(t *testing.T) {
	old := MaxUnpacked
	MaxUnpacked = 1000
	defer func() { MaxUnpacked = old }()
	dir := t.TempDir()
	p := filepath.Join(dir, "big.tar.gz")
	os.WriteFile(p, tgz(t, map[string]string{"a": strings.Repeat("x", 600), "b": strings.Repeat("y", 600)}), 0o644)
	if err := Extract(p, "big.tar.gz", filepath.Join(dir, "out")); err == nil {
		t.Fatal("expected unpack limit error")
	}
}

func TestArchiveNameFromRedirects(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cli/win64": // like getmonero.org: short link to the real name
			http.Redirect(w, r, "/files/monero-win-x64-v0.18.4.4.zip", http.StatusFound)
		case "/files/monero-win-x64-v0.18.4.4.zip":
			w.Write([]byte("x"))
		case "/disp":
			w.Header().Set("Content-Disposition", `attachment; filename="p2pool-v4.9-windows-x64.zip"`)
			w.Write([]byte("x"))
		}
	}))
	defer srv.Close()
	for u, want := range map[string]string{
		srv.URL + "/cli/win64": "monero-win-x64-v0.18.4.4.zip",
		srv.URL + "/disp":      "p2pool-v4.9-windows-x64.zip",
	} {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := archiveName(resp); got != want {
			t.Errorf("%s: got %q, want %q", u, got, want)
		}
	}
}

func TestChecksumsInReleaseNotes(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("asset name below is for linux/amd64")
	}
	asset := "xmrig-9.9.9-linux-static-x64.tar.gz"
	archive := tgz(t, map[string]string{"xmrig-9.9.9/xmrig": "fake"})
	sum := sha256.Sum256(archive)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/xmrig/xmrig/releases/latest":
			notes := fmt.Sprintf("# Changes\n```\nSHA256SUMS\n%s  %s\n```", hex.EncodeToString(sum[:]), asset)
			b, _ := json.Marshal(map[string]any{"tag_name": "v9.9.9", "body": notes, "assets": []map[string]string{
				{"name": asset, "browser_download_url": srv.URL + "/dl/" + asset},
				{"name": "xmrig-9.9.9-windows-gcc-x64.zip", "browser_download_url": srv.URL + "/dl/gcc.zip"},
			}})
			w.Write(b)
		case "/dl/" + asset:
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	GitHubAPI = srv.URL
	AllowAnyHost = true
	defer func() { AllowAnyHost = false }()
	if _, err := Install(t.TempDir(), XMRig, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
}

func TestXMRigWindowsAssetName(t *testing.T) {
	// Current XMRig releases name the Windows build like this; the gcc build
	// is a different file and must not be picked.
	re := regexp.MustCompile(`-windows-x64\.zip$`)
	if !re.MatchString("xmrig-6.26.0-windows-x64.zip") || re.MatchString("xmrig-6.26.0-windows-gcc-x64.zip") {
		t.Fatal("pattern doesn't match XMRig's current Windows file name")
	}
}

func TestAntivirusRemovalIsExplained(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, string(XMRig))
	os.MkdirAll(folder, 0o755)
	// Installed earlier (release marker present), but the program file is gone.
	os.WriteFile(filepath.Join(folder, releaseFile), []byte("xmrig-6.27.0-windows-x64.zip"), 0o644)
	_, err := Ensure(dir, XMRig, func(string, ...any) {})
	if !errors.Is(err, ErrAntivirus) || !strings.Contains(err.Error(), "Add an exclusion") {
		t.Fatalf("got %v", err)
	}
	if _, statErr := os.Stat(folder); !os.IsNotExist(statErr) {
		t.Fatal("the broken install should be cleared so the next start downloads again")
	}
}
