// Package fetch downloads the official monerod, P2Pool and XMRig releases,
// checks their SHA-256 against the checksum file published with each release,
// and unpacks them. Nothing is bundled with Averion P2Pool itself: these are
// separate GPL/BSD programs that the app runs as separate processes.
package fetch

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Tool is one external program the app can run.
type Tool string

const (
	Monerod Tool = "monerod"
	P2Pool  Tool = "p2pool"
	XMRig   Tool = "xmrig"
)

// Endpoints can be overridden (tests, mirrors).
var (
	GitHubAPI    = "https://api.github.com"
	MoneroCLI    = "https://downloads.getmonero.org/cli"
	MoneroHashes = "https://www.getmonero.org/downloads/hashes.txt"
	Client       = &http.Client{
		Timeout: 30 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return checkURL(req.URL)
		},
	}
	ProgressEvery = 8 << 20
)

// ExeName returns the executable file name for a tool on this OS.
func ExeName(t Tool) string {
	if runtime.GOOS == "windows" {
		return string(t) + ".exe"
	}
	return string(t)
}

// Find returns the path of an already-installed tool under dir, or "".
func Find(dir string, t Tool) string { return findIn(filepath.Join(dir, string(t)), t) }

func findIn(root string, t Tool) string {
	var found string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == ExeName(t) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// Ensure makes sure the tool is installed under dir and returns its path.
func Ensure(dir string, t Tool, logf func(string, ...any)) (string, error) {
	if p := Find(dir, t); p != "" {
		return p, nil
	}
	if Installed(dir, t) != "" {
		// It was installed and its program file has since vanished: an
		// antivirus removed it. Say so instead of silently re-downloading.
		// The next attempt downloads it again, in case the user added an
		// exclusion rather than restoring the file.
		folder := filepath.Join(dir, string(t))
		os.RemoveAll(folder)
		return "", antivirusError(t, folder)
	}
	return Install(dir, t, logf)
}

// Removed reports whether t was installed under dir but its program file
// has since disappeared (an antivirus removed it).
func Removed(dir string, t Tool) bool {
	return Installed(dir, t) != "" && Find(dir, t) == ""
}

// AntivirusError explains to the user that t was removed by an antivirus.
func AntivirusError(dir string, t Tool) error {
	return antivirusError(t, filepath.Join(dir, string(t)))
}

// ErrAntivirus marks errors where an antivirus removed a downloaded program.
var ErrAntivirus = errors.New("removed by antivirus")

func antivirusError(t Tool, folder string) error {
	return fmt.Errorf("%w: your antivirus (for example Windows Security) removed %s. "+
		"Antivirus programs flag every copy of XMRig and often P2Pool and Monero, because malware bundles them; "+
		"this copy matched its publisher's official checksum. To mine, open Windows Security > Virus & threat protection > "+
		"Manage settings > Exclusions > Add an exclusion > Folder and choose %s (or, in Protection history, choose Actions > Allow on device if it offers it), then start again",
		ErrAntivirus, ExeName(t), folder)
}

// Install downloads the latest official release of t, verifies it, and
// replaces any installed copy. The old copy stays in place until the new one
// is fully unpacked, so a failure never leaves a half-installed program.
func Install(dir string, t Tool, logf func(string, ...any)) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	url, hashURL, sums, err := urls(t)
	if err != nil {
		return "", fmt.Errorf("%s: finding download: %w", t, err)
	}
	logf("%s: downloading %s", t, url)
	archive, finalName, err := download(url, dir, logf)
	if err != nil {
		return "", fmt.Errorf("%s: download: %w", t, err)
	}
	defer os.Remove(archive)

	if sums == "" {
		if sums, err = getText(hashURL); err != nil {
			return "", fmt.Errorf("%s: fetching checksums: %w", t, err)
		}
	}
	want, err := FindHash(sums, finalName)
	if err != nil {
		return "", fmt.Errorf("%s: %w", t, err)
	}
	got, err := fileSHA256(archive)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(got, want) {
		return "", fmt.Errorf("%s: CHECKSUM MISMATCH for %s (got %s, want %s); the file was deleted", t, finalName, got, want)
	}
	logf("%s: checksum OK (%s)", t, want)

	dest := filepath.Join(dir, string(t))
	stage := dest + ".new"
	os.RemoveAll(stage)
	if err := Extract(archive, finalName, stage); err != nil {
		os.RemoveAll(stage)
		return "", fmt.Errorf("%s: unpacking: %w", t, err)
	}
	if findIn(stage, t) == "" {
		os.RemoveAll(stage)
		return "", fmt.Errorf("%s: %s not found in archive", t, ExeName(t))
	}
	if err := os.WriteFile(filepath.Join(stage, releaseFile), []byte(finalName), 0o644); err != nil {
		os.RemoveAll(stage)
		return "", err
	}
	old := dest + ".old"
	os.RemoveAll(old)
	if _, err := os.Stat(dest); err == nil {
		if err := os.Rename(dest, old); err != nil {
			os.RemoveAll(stage)
			return "", fmt.Errorf("%s: replacing the old version (is it still running?): %w", t, err)
		}
	}
	if err := os.Rename(stage, dest); err != nil {
		os.Rename(old, dest) // put the old version back
		return "", err
	}
	os.RemoveAll(old)
	p := Find(dir, t)
	if runtime.GOOS == "windows" && p != "" {
		// Antivirus scanners usually act within a few seconds of a new file.
		time.Sleep(AntivirusWait)
		p = Find(dir, t)
	}
	if p == "" {
		return "", antivirusError(t, dest)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(p, 0o755)
	}
	logf("%s: installed %s", t, finalName)
	return p, nil
}

const releaseFile = ".averion-release"

// Installed returns the release file name of the installed copy of t (for
// example "p2pool-v4.9-windows-x64.zip"), or "" if unknown.
func Installed(dir string, t Tool) string {
	b, _ := os.ReadFile(filepath.Join(dir, string(t), releaseFile))
	return strings.TrimSpace(string(b))
}

// Latest returns the file name of the newest official release of t for this
// computer, without downloading it.
func Latest(t Tool) (string, error) {
	switch t {
	case Monerod:
		u, _, err := moneroURLs()
		if err != nil {
			return "", err
		}
		req, _ := http.NewRequest("HEAD", u, nil)
		req.Header.Set("User-Agent", "averion-p2pool")
		resp, err := Client.Do(req)
		if err != nil {
			return "", err
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("%s", resp.Status)
		}
		return path.Base(resp.Request.URL.Path), nil
	default:
		u, _, _, err := urls(t)
		if err != nil {
			return "", err
		}
		return path.Base(u), nil
	}
}

// urls returns the download URL and either a checksum-file URL or the
// checksum text itself.
func urls(t Tool) (url, sumsURL, sumsText string, err error) {
	switch t {
	case Monerod:
		u, h, err := moneroURLs()
		return u, h, "", err
	case P2Pool:
		return githubRelease("SChernykh/p2pool", p2poolAsset())
	case XMRig:
		a := xmrigAsset()
		if a == nil {
			return "", "", "", fmt.Errorf("XMRig has no official build for %s/%s. Build it from XMRig's source and put it in the tools/xmrig folder; on a Raspberry Pi, scripts/install-pi-worker.sh does this", runtime.GOOS, runtime.GOARCH)
		}
		return githubRelease("xmrig/xmrig", a)
	}
	return "", "", "", fmt.Errorf("unknown tool %q", t)
}

// AntivirusWait is how long to wait after unpacking before checking that an
// antivirus hasn't removed the program (Windows only).
var AntivirusWait = 3 * time.Second

// Limits that keep a broken or hostile download from filling the disk.
var (
	MaxDownload int64 = 512 << 20 // per archive
	MaxUnpacked int64 = 2 << 30   // per archive, all files together
)

// officialHost reports whether downloads may come from host. Releases are
// only fetched from the publishers' own sites (and GitHub's file storage).
func officialHost(host string) bool {
	switch strings.ToLower(host) {
	case "api.github.com", "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com",
		"downloads.getmonero.org", "dlsrc.getmonero.org", "web.getmonero.org", "www.getmonero.org", "getmonero.org":
		return true
	}
	return false
}

// checkURL is used by the HTTP client on every request, redirects included.
func checkURL(u *neturl.URL) error {
	if AllowAnyHost {
		return nil
	}
	if u.Scheme != "https" || !officialHost(u.Hostname()) {
		return fmt.Errorf("refusing to download from %s (not an official release site)", u.Host)
	}
	return nil
}

// AllowAnyHost turns off the official-site check (tests only).
var AllowAnyHost = false

func p2poolAsset() *regexp.Regexp {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64":
		return regexp.MustCompile(`windows-x64\.zip$`)
	case "darwin/arm64":
		return regexp.MustCompile(`macos-aarch64\.tar\.gz$`)
	case "darwin/amd64":
		return regexp.MustCompile(`macos-x64\.tar\.gz$`)
	case "linux/arm64":
		return regexp.MustCompile(`linux-aarch64\.tar\.gz$`)
	default:
		return regexp.MustCompile(`linux-x64\.tar\.gz$`)
	}
}

func xmrigAsset() *regexp.Regexp {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64":
		return regexp.MustCompile(`-windows-x64\.zip$`) // not the -windows-gcc-x64 build
	case "windows/arm64":
		return regexp.MustCompile(`-windows-arm64\.zip$`)
	case "darwin/arm64":
		return regexp.MustCompile(`-macos-arm64\.tar\.gz$`)
	case "darwin/amd64":
		return regexp.MustCompile(`-macos-x64\.tar\.gz$`)
	case "linux/amd64":
		return regexp.MustCompile(`-linux-static-x64\.tar\.gz$`)
	}
	return nil // XMRig publishes no official build for this system
}

func moneroURLs() (string, string, error) {
	plat := map[string]string{
		"windows/amd64": "win64", "linux/amd64": "linux64", "linux/arm64": "linuxarm8",
		"darwin/amd64": "mac64", "darwin/arm64": "macarm8",
	}[runtime.GOOS+"/"+runtime.GOARCH]
	if plat == "" {
		return "", "", fmt.Errorf("no monerod build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return MoneroCLI + "/" + plat, MoneroHashes, nil
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

var sumsName = regexp.MustCompile(`(?i)(sha256|sums|checksum)`)

func githubURLs(repo string, asset *regexp.Regexp) (string, string, error) {
	u, sums, _, err := githubRelease(repo, asset)
	return u, sums, err
}

// githubRelease finds the asset for this computer and where its checksums are:
// a checksum file in the release, or else a checksum list in the release notes
// (both come from the publisher's own release over HTTPS).
func githubRelease(repo string, asset *regexp.Regexp) (url, sumsURL, sumsText string, err error) {
	body, err := getText(GitHubAPI + "/repos/" + repo + "/releases/latest")
	if err != nil {
		return "", "", "", err
	}
	var rel ghRelease
	if err := json.Unmarshal([]byte(body), &rel); err != nil {
		return "", "", "", err
	}
	var name string
	for _, a := range rel.Assets {
		switch {
		case asset.MatchString(a.Name):
			url, name = a.URL, a.Name
		case sumsName.MatchString(a.Name) && !strings.HasSuffix(a.Name, ".sig"):
			sumsURL = a.URL
		}
	}
	if url == "" {
		return "", "", "", fmt.Errorf("release %s has no download for this computer", rel.TagName)
	}
	if sumsURL == "" {
		if _, err := FindHash(rel.Body, name); err != nil {
			return "", "", "", fmt.Errorf("release %s has no checksums; refusing to install unverified", rel.TagName)
		}
		sumsText = rel.Body
	}
	return url, sumsURL, sumsText, nil
}

var hex64 = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)

// FindHash finds the SHA-256 for fileName in a checksum listing. It handles
// "HASH  name" lines (XMRig, Monero) and "Name: x / SHA256: HASH" blocks (P2Pool).
func FindHash(sums, fileName string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(sums, "\r", ""), "\n")
	for i, l := range lines {
		if !strings.Contains(l, fileName) {
			continue
		}
		for j := i; j < len(lines) && j <= i+4; j++ {
			if j > i && strings.HasPrefix(strings.TrimSpace(lines[j]), "Name:") {
				break
			}
			if m := hex64.FindString(lines[j]); m != "" {
				return strings.ToLower(m), nil
			}
		}
	}
	return "", fmt.Errorf("no published checksum for %s; refusing to install unverified", fileName)
}

func getText(url string) (string, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	if err := checkURL(req.URL); err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "averion-p2pool")
	resp, err := Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), err
}

func download(url, dir string, logf func(string, ...any)) (string, string, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", "", err
	}
	if err := checkURL(req.URL); err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "averion-p2pool")
	resp, err := Client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("%s", resp.Status)
	}
	if resp.ContentLength > MaxDownload {
		return "", "", fmt.Errorf("file is unexpectedly large (%d MB)", resp.ContentLength>>20)
	}
	name := archiveName(resp)
	if name == "" {
		return "", "", fmt.Errorf("couldn't tell the downloaded file's name")
	}
	f, err := os.CreateTemp(dir, "dl-*")
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	var n, next int64 = 0, int64(ProgressEvery)
	buf := make([]byte, 64<<10)
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			if _, err := f.Write(buf[:k]); err != nil {
				os.Remove(f.Name())
				return "", "", err
			}
			n += int64(k)
			if n > MaxDownload {
				f.Close()
				os.Remove(f.Name())
				return "", "", fmt.Errorf("file is unexpectedly large (over %d MB)", MaxDownload>>20)
			}
			if n >= next {
				logf("  %d MB of %d MB", n>>20, resp.ContentLength>>20)
				next += int64(ProgressEvery)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			os.Remove(f.Name())
			return "", "", rerr
		}
	}
	return f.Name(), name, nil
}

var archiveExt = regexp.MustCompile(`(?i)\.(zip|tar\.gz|tgz|tar\.bz2)$`)

// archiveName finds the release file's real name. GitHub redirects release
// downloads to storage URLs named by random IDs, while getmonero.org
// redirects a short link (/cli/win64) to the real file name. So: use the
// server's Content-Disposition name if any, else the last URL in the
// redirect chain whose path ends in an archive name.
func archiveName(resp *http.Response) string {
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
		if n := path.Base(params["filename"]); archiveExt.MatchString(n) {
			return n
		}
	}
	for r := resp.Request; r != nil; {
		if n := path.Base(r.URL.Path); archiveExt.MatchString(n) {
			return n
		}
		if r.Response == nil {
			break
		}
		r = r.Response.Request
	}
	return ""
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Extract unpacks a .zip, .tar.gz or .tar.bz2 archive into dest, refusing
// paths that would escape dest.
func Extract(archive, name, dest string) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	budget := MaxUnpacked
	switch {
	case strings.HasSuffix(name, ".zip"):
		return unzip(archive, dest, &budget)
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		f, err := os.Open(archive)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		return untar(tar.NewReader(gz), dest, &budget)
	case strings.HasSuffix(name, ".tar.bz2"):
		return untarBz2(archive, dest, &budget)
	}
	return fmt.Errorf("unsupported archive type: %s", name)
}

func safeJoin(dest, name string) (string, error) {
	p := filepath.Join(dest, filepath.FromSlash(name))
	if !strings.HasPrefix(p, filepath.Clean(dest)+string(os.PathSeparator)) {
		return "", fmt.Errorf("unsafe path in archive: %s", name)
	}
	return p, nil
}

func unzip(archive, dest string, budget *int64) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		p, err := safeJoin(dest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			os.MkdirAll(p, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = writeFile(p, rc, f.Mode(), budget)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func untar(tr *tar.Reader, dest string, budget *int64) error {
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p, err := safeJoin(dest, h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := writeFile(p, tr, os.FileMode(h.Mode), budget); err != nil {
				return err
			}
		}
	}
}

func writeFile(p string, r io.Reader, mode os.FileMode, budget *int64) error {
	mode = mode.Perm()&0o755 | 0o600 // no setuid/setgid/sticky or world-writable bits
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, *budget+1))
	*budget -= n
	if err == nil && *budget < 0 {
		err = fmt.Errorf("archive unpacks to more than %d MB", MaxUnpacked>>20)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func untarBz2(archive, dest string, budget *int64) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	return untar(tar.NewReader(bzip2.NewReader(f)), dest, budget)
}
