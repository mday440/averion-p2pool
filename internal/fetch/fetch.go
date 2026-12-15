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
	"fmt"
	"io"
	"net/http"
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
	GitHubAPI     = "https://api.github.com"
	MoneroCLI     = "https://downloads.getmonero.org/cli"
	MoneroHashes  = "https://www.getmonero.org/downloads/hashes.txt"
	Client        = &http.Client{Timeout: 30 * time.Minute}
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
func Find(dir string, t Tool) string {
	var found string
	root := filepath.Join(dir, string(t))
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
	var url, hashURL string
	var err error
	switch t {
	case Monerod:
		url, hashURL, err = moneroURLs()
	case P2Pool:
		url, hashURL, err = githubURLs("SChernykh/p2pool", p2poolAsset())
	case XMRig:
		url, hashURL, err = githubURLs("xmrig/xmrig", xmrigAsset())
	default:
		err = fmt.Errorf("unknown tool %q", t)
	}
	if err != nil {
		return "", fmt.Errorf("%s: finding download: %w", t, err)
	}
	logf("%s: downloading %s", t, url)
	archive, finalName, err := download(url, dir, logf)
	if err != nil {
		return "", fmt.Errorf("%s: download: %w", t, err)
	}
	defer os.Remove(archive)

	sums, err := getText(hashURL)
	if err != nil {
		return "", fmt.Errorf("%s: fetching checksums: %w", t, err)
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
	_ = os.RemoveAll(dest)
	if err := Extract(archive, finalName, dest); err != nil {
		return "", fmt.Errorf("%s: unpacking: %w", t, err)
	}
	p := Find(dir, t)
	if p == "" {
		return "", fmt.Errorf("%s: %s not found in archive", t, ExeName(t))
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(p, 0o755)
	}
	logf("%s: installed at %s", t, p)
	return p, nil
}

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
		return regexp.MustCompile(`msvc-win64\.zip$`)
	case "darwin/arm64":
		return regexp.MustCompile(`macos-arm64\.tar\.gz$`)
	case "darwin/amd64":
		return regexp.MustCompile(`macos-x64\.tar\.gz$`)
	default:
		return regexp.MustCompile(`linux-static-x64\.tar\.gz$`)
	}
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
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

var sumsName = regexp.MustCompile(`(?i)(sha256|sums|checksum)`)

func githubURLs(repo string, asset *regexp.Regexp) (string, string, error) {
	body, err := getText(GitHubAPI + "/repos/" + repo + "/releases/latest")
	if err != nil {
		return "", "", err
	}
	var rel ghRelease
	if err := json.Unmarshal([]byte(body), &rel); err != nil {
		return "", "", err
	}
	var url, sums string
	for _, a := range rel.Assets {
		switch {
		case asset.MatchString(a.Name):
			url = a.URL
		case sumsName.MatchString(a.Name) && !strings.HasSuffix(a.Name, ".sig"):
			sums = a.URL
		}
	}
	if url == "" {
		return "", "", fmt.Errorf("release %s has no asset for this computer", rel.TagName)
	}
	if sums == "" {
		return "", "", fmt.Errorf("release %s has no checksum file; refusing to install unverified", rel.TagName)
	}
	return url, sums, nil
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
	req, _ := http.NewRequest("GET", url, nil)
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
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "averion-p2pool")
	resp, err := Client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("%s", resp.Status)
	}
	name := path.Base(resp.Request.URL.Path) // name after redirects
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
	switch {
	case strings.HasSuffix(name, ".zip"):
		return unzip(archive, dest)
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
		return untar(tar.NewReader(gz), dest)
	case strings.HasSuffix(name, ".tar.bz2"):
		return untarBz2(archive, dest)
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

func unzip(archive, dest string) error {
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
		err = writeFile(p, rc, f.Mode())
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func untar(tr *tar.Reader, dest string) error {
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
			if err := writeFile(p, tr, os.FileMode(h.Mode)); err != nil {
				return err
			}
		}
	}
}

func writeFile(p string, r io.Reader, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o644
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func untarBz2(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	return untar(tar.NewReader(bzip2.NewReader(f)), dest)
}
