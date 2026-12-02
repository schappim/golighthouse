// Package toolchain finds or installs what Lighthouse needs to run: Node.js,
// the Lighthouse CLI itself and a Chrome browser. Anything missing is
// downloaded into golighthouse's own cache directory, so the only thing a
// user installs is the golighthouse binary.
package toolchain

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"golighthouse/internal/browser"
)

// Options controls where tools live and which versions are wanted.
type Options struct {
	Home              string // cache directory; default Home()
	LighthouseVersion string // npm version or tag; default "latest" on first install
	Update            bool   // reinstall Lighthouse even if one is present
	Log               func(format string, args ...any)
}

// Tools is the resolved toolchain.
type Tools struct {
	Home              string `json:"home"`
	Node              string `json:"node"`
	NodeVersion       string `json:"nodeVersion"`
	NodeSource        string `json:"nodeSource"` // "system", "managed" or ""
	LighthouseCLI     string `json:"lighthouseCli"`
	LighthouseVersion string `json:"lighthouseVersion"`
	LighthouseNode    string `json:"lighthouseNodeRequirement,omitempty"`
	Chrome            string `json:"chrome"`
	ChromeSource      string `json:"chromeSource"` // "system", "managed" or ""
}

// Home is golighthouse's cache directory: $GOLIGHTHOUSE_HOME, or
// golighthouse under the user cache directory.
func Home() string {
	if h := os.Getenv("GOLIGHTHOUSE_HOME"); h != "" {
		return h
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "golighthouse")
	}
	return filepath.Join(os.TempDir(), "golighthouse")
}

func (o *Options) home() string {
	if o.Home != "" {
		return o.Home
	}
	return Home()
}

func (o *Options) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// bootstrapNode is the oldest Node.js that can run a current npm and
// Lighthouse installer. The installed Lighthouse states its own need,
// which is checked afterwards.
const bootstrapNode = "20.0.0"

type version [3]int

func parseVersion(s string) (version, bool) {
	var v version
	m := regexp.MustCompile(`(\d+)(?:\.(\d+))?(?:\.(\d+))?`).FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	for i := 0; i < 3; i++ {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

func (v version) less(o version) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] < o[i]
		}
	}
	return false
}

// satisfies checks a version against an npm engines range. It understands
// the ">=X.Y" alternatives Node packages use ("^20 || >=22.19") and treats
// anything it cannot read as satisfied.
func satisfies(have, engines string) bool {
	hv, ok := parseVersion(have)
	if !ok || strings.TrimSpace(engines) == "" {
		return true
	}
	understood := false
	for _, alt := range strings.Split(engines, "||") {
		alt = strings.TrimSpace(alt)
		var min version
		var parsed bool
		switch {
		case strings.HasPrefix(alt, ">="):
			min, parsed = parseVersion(alt[2:])
			if parsed {
				understood = true
				if !hv.less(min) {
					return true
				}
			}
		case strings.HasPrefix(alt, "^"):
			min, parsed = parseVersion(alt[1:])
			if parsed {
				understood = true
				if hv[0] == min[0] && !hv.less(min) {
					return true
				}
			}
		}
	}
	return !understood
}

func nodeVersion(node string) string {
	out, err := exec.Command(node, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
}

func systemNode() (path, ver string) {
	p, err := exec.LookPath("node")
	if err != nil {
		return "", ""
	}
	if v := nodeVersion(p); v != "" {
		return p, v
	}
	return "", ""
}

func nodeBin(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "node.exe")
	}
	return filepath.Join(dir, "bin", "node")
}

func npmCLI(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "node_modules", "npm", "bin", "npm-cli.js")
	}
	return filepath.Join(dir, "lib", "node_modules", "npm", "bin", "npm-cli.js")
}

// managedNode returns the newest Node.js already in the cache.
func managedNode(home string) (path, ver string) {
	entries, _ := os.ReadDir(filepath.Join(home, "node"))
	var versions []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "v") {
			if _, err := os.Stat(nodeBin(filepath.Join(home, "node", e.Name()))); err == nil {
				versions = append(versions, e.Name())
			}
		}
	}
	if len(versions) == 0 {
		return "", ""
	}
	sort.Slice(versions, func(i, j int) bool {
		a, _ := parseVersion(versions[i])
		b, _ := parseVersion(versions[j])
		return b.less(a)
	})
	return nodeBin(filepath.Join(home, "node", versions[0])), strings.TrimPrefix(versions[0], "v")
}

// installNode downloads the current Node.js LTS release from nodejs.org,
// verifies it against the release's SHASUMS256.txt and unpacks it.
func installNode(ctx context.Context, o *Options) (path, ver string, err error) {
	var platform, ext string
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		platform, ext = "darwin-arm64", "tar.gz"
	case "darwin/amd64":
		platform, ext = "darwin-x64", "tar.gz"
	case "linux/amd64":
		platform, ext = "linux-x64", "tar.gz"
	case "linux/arm64":
		platform, ext = "linux-arm64", "tar.gz"
	case "windows/amd64":
		platform, ext = "win-x64", "zip"
	case "windows/arm64":
		platform, ext = "win-arm64", "zip"
	default:
		return "", "", fmt.Errorf("no prebuilt Node.js for %s/%s; install Node.js yourself and re-run", runtime.GOOS, runtime.GOARCH)
	}
	index, err := fetchBytes(ctx, "https://nodejs.org/dist/index.json")
	if err != nil {
		return "", "", fmt.Errorf("could not list Node.js releases: %v", err)
	}
	var releases []struct {
		Version string `json:"version"`
		LTS     any    `json:"lts"`
	}
	if err := json.Unmarshal(index, &releases); err != nil {
		return "", "", fmt.Errorf("could not read the Node.js release list: %v", err)
	}
	tag := ""
	for _, r := range releases {
		if name, ok := r.LTS.(string); ok && name != "" {
			tag = r.Version
			break
		}
	}
	if tag == "" {
		return "", "", errors.New("no Node.js LTS release found")
	}
	file := fmt.Sprintf("node-%s-%s.%s", tag, platform, ext)
	base := "https://nodejs.org/dist/" + tag + "/"
	sums, err := fetchBytes(ctx, base+"SHASUMS256.txt")
	if err != nil {
		return "", "", fmt.Errorf("could not fetch Node.js checksums: %v", err)
	}
	want := ""
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[1] == file {
			want = f[0]
		}
	}
	if want == "" {
		return "", "", fmt.Errorf("%s is not listed in the Node.js checksums", file)
	}
	home := o.home()
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", "", err
	}
	o.logf("Downloading Node.js %s (%s)...", tag, platform)
	archive, got, err := download(ctx, base+file, home)
	if err != nil {
		return "", "", err
	}
	defer os.Remove(archive)
	if got != want {
		return "", "", fmt.Errorf("checksum mismatch for %s (expected %s, got %s)", file, want, got)
	}
	final := filepath.Join(home, "node", tag)
	err = installInto(final, func(tmp string) error {
		if ext == "zip" {
			return unzip(archive, tmp, 1)
		}
		return untarGz(archive, tmp, 1)
	})
	if err != nil {
		return "", "", fmt.Errorf("could not unpack Node.js: %v", err)
	}
	return nodeBin(final), strings.TrimPrefix(tag, "v"), nil
}

type lighthousePackage struct {
	Version string `json:"version"`
	Engines struct {
		Node string `json:"node"`
	} `json:"engines"`
}

func lighthouseDir(home string) string { return filepath.Join(home, "lighthouse") }

func installedLighthouse(home string) (cli string, pkg lighthousePackage) {
	root := filepath.Join(lighthouseDir(home), "node_modules", "lighthouse")
	raw, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil || json.Unmarshal(raw, &pkg) != nil || pkg.Version == "" {
		return "", lighthousePackage{}
	}
	cli = filepath.Join(root, "cli", "index.js")
	if _, err := os.Stat(cli); err != nil {
		return "", lighthousePackage{}
	}
	return cli, pkg
}

// installLighthouse runs npm to put Lighthouse in the cache directory.
func installLighthouse(ctx context.Context, o *Options, node, nodeSource, spec string) error {
	dir := lighthouseDir(o.home())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	args := []string{"install", "--prefix", dir, "--no-audit", "--no-fund", "--loglevel=error", "lighthouse@" + spec}
	var cmd *exec.Cmd
	if nodeSource == "managed" {
		cmd = exec.CommandContext(ctx, node, append([]string{npmCLI(filepath.Dir(filepath.Dir(node)))}, args...)...)
		if runtime.GOOS == "windows" {
			cmd = exec.CommandContext(ctx, node, append([]string{npmCLI(filepath.Dir(node))}, args...)...)
		}
		// npm runs lifecycle scripts with "node" from PATH.
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(node)+string(os.PathListSeparator)+os.Getenv("PATH"))
	} else {
		npm, err := exec.LookPath("npm")
		if err != nil {
			return errors.New("npm is not on PATH next to node")
		}
		cmd = exec.CommandContext(ctx, npm, args...)
	}
	o.logf("Installing Lighthouse (%s) with npm...", spec)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("npm install lighthouse failed: %v\n%s", err, tail(string(out), 15))
	}
	return nil
}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimSpace(s), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

// Inspect reports what is available right now, installing nothing.
func Inspect(o Options) *Tools {
	home := o.home()
	t := &Tools{Home: home}
	t.LighthouseCLI, _ = installedLighthouse(home)
	_, pkg := installedLighthouse(home)
	t.LighthouseVersion, t.LighthouseNode = pkg.Version, pkg.Engines.Node
	need := pkg.Engines.Node
	if need == "" {
		need = ">=" + bootstrapNode
	}
	if p, v := systemNode(); p != "" && satisfies(v, need) {
		t.Node, t.NodeVersion, t.NodeSource = p, v, "system"
	} else if p, v := managedNode(home); p != "" {
		t.Node, t.NodeVersion, t.NodeSource = p, v, "managed"
	} else if p, v := systemNode(); p != "" {
		t.Node, t.NodeVersion, t.NodeSource = p, v, "system (too old for Lighthouse)"
	}
	t.Chrome, t.ChromeSource = findChrome(home)
	return t
}

// Ensure returns a working toolchain, downloading whatever is missing.
func Ensure(ctx context.Context, o Options) (*Tools, error) {
	home := o.home()
	t := &Tools{Home: home}

	pickNode := func(need string) error {
		if p, v := systemNode(); p != "" && satisfies(v, need) {
			t.Node, t.NodeVersion, t.NodeSource = p, v, "system"
			return nil
		}
		if p, v := managedNode(home); p != "" && satisfies(v, need) {
			t.Node, t.NodeVersion, t.NodeSource = p, v, "managed"
			return nil
		}
		if _, v := systemNode(); v != "" {
			o.logf("Node.js %s on PATH does not meet %s; golighthouse will use its own copy.", v, need)
		}
		p, v, err := installNode(ctx, &o)
		if err != nil {
			return err
		}
		if !satisfies(v, need) {
			return fmt.Errorf("Lighthouse needs Node.js %s, but the current LTS is %s; install a newer Node.js and re-run", need, v)
		}
		t.Node, t.NodeVersion, t.NodeSource = p, v, "managed"
		return nil
	}

	cli, pkg := installedLighthouse(home)
	wanted := o.LighthouseVersion
	reinstall := cli == "" || o.Update || (wanted != "" && wanted != "latest" && wanted != pkg.Version)
	if reinstall {
		if wanted == "" {
			wanted = "latest"
		}
		if err := pickNode(">=" + bootstrapNode); err != nil {
			return nil, err
		}
		if err := installLighthouse(ctx, &o, t.Node, t.NodeSource, wanted); err != nil {
			return nil, err
		}
		if cli, pkg = installedLighthouse(home); cli == "" {
			return nil, errors.New("Lighthouse was installed but its CLI could not be found")
		}
	}
	t.LighthouseCLI, t.LighthouseVersion, t.LighthouseNode = cli, pkg.Version, pkg.Engines.Node
	if err := pickNode(pkg.Engines.Node); err != nil {
		return nil, err
	}
	chrome, source, err := EnsureChrome(ctx, o)
	if err != nil {
		return nil, err
	}
	t.Chrome, t.ChromeSource = chrome, source
	return t, nil
}

func findChrome(home string) (path, source string) {
	if p := browser.FindChrome(); p != "" {
		return p, "system"
	}
	if p := managedChrome(home); p != "" {
		return p, "managed"
	}
	return "", ""
}

// EnsureChrome returns a Chrome binary, downloading Chrome for Testing
// when the machine has no Chrome, Chromium or Edge.
func EnsureChrome(ctx context.Context, o Options) (path, source string, err error) {
	if p, s := findChrome(o.home()); p != "" {
		return p, s, nil
	}
	p, err := installChrome(ctx, &o)
	if err != nil {
		return "", "", err
	}
	return p, "managed", nil
}

func chromeBinaryName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Google Chrome for Testing"
	case "windows":
		return "chrome.exe"
	}
	return "chrome"
}

func managedChrome(home string) string {
	entries, _ := os.ReadDir(filepath.Join(home, "chrome"))
	var found string
	for i := len(entries) - 1; i >= 0 && found == ""; i-- {
		if !entries[i].IsDir() || strings.HasPrefix(entries[i].Name(), ".") {
			continue
		}
		_ = filepath.WalkDir(filepath.Join(home, "chrome", entries[i].Name()), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == chromeBinaryName() {
				found = p
				return filepath.SkipAll
			}
			return nil
		})
	}
	return found
}

// installChrome downloads the stable Chrome for Testing build.
func installChrome(ctx context.Context, o *Options) (string, error) {
	var platform string
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		platform = "mac-arm64"
	case "darwin/amd64":
		platform = "mac-x64"
	case "linux/amd64":
		platform = "linux64"
	case "linux/arm64":
		platform = "linux-arm64"
	case "windows/amd64":
		platform = "win64"
	default:
		return "", fmt.Errorf("no Chrome found and no Chrome for Testing build for %s/%s; install Chrome or Chromium, or set CHROME_PATH", runtime.GOOS, runtime.GOARCH)
	}
	raw, err := fetchBytes(ctx, "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json")
	if err != nil {
		return "", fmt.Errorf("no Chrome found, and the Chrome for Testing list could not be fetched: %v", err)
	}
	var list struct {
		Channels map[string]struct {
			Version   string `json:"version"`
			Downloads map[string][]struct {
				Platform string `json:"platform"`
				URL      string `json:"url"`
			} `json:"downloads"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return "", err
	}
	stable := list.Channels["Stable"]
	url := ""
	for _, d := range stable.Downloads["chrome"] {
		if d.Platform == platform {
			url = d.URL
		}
	}
	if url == "" {
		return "", fmt.Errorf("no Chrome found and Chrome for Testing has no %s build; install Chrome or Chromium, or set CHROME_PATH", platform)
	}
	home := o.home()
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", err
	}
	o.logf("No Chrome found. Downloading Chrome for Testing %s (%s)...", stable.Version, platform)
	archive, _, err := download(ctx, url, home)
	if err != nil {
		return "", err
	}
	defer os.Remove(archive)
	final := filepath.Join(home, "chrome", stable.Version)
	if err := installInto(final, func(tmp string) error { return unzip(archive, tmp, 0) }); err != nil {
		return "", fmt.Errorf("could not unpack Chrome: %v", err)
	}
	if p := managedChrome(home); p != "" {
		return p, nil
	}
	return "", errors.New("Chrome for Testing was downloaded but its binary could not be found")
}
