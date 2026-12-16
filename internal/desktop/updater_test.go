package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.3", "0.1.2", 1},
		{"v0.2.0", "0.1.9", 1},
		{"1.0.0", "0.9.9", 1},
		{"v0.1.2", "0.1.2", 0},
		{"0.1.2", "0.1.3", -1},
		{"0.2.0", "0.2.0-beta.1", 1},
		{"0.2.0-beta.1", "0.2.0", -1},
		{"0.2.0-beta.2", "0.2.0-beta.1", 1},
	}
	for _, tc := range cases {
		if got := CompareVersion(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersion(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestDetectAppBundle(t *testing.T) {
	if got := detectAppBundle("/Applications/Feilian Proxy.app/Contents/MacOS/feilian-proxy"); got != "/Applications/Feilian Proxy.app" {
		t.Fatalf("got %q", got)
	}
	if got := detectAppBundle("/tmp/feilian-proxy"); got != "" {
		t.Fatalf("expected empty for standalone binary, got %q", got)
	}
}

func TestParseSHA256Sums(t *testing.T) {
	validHash := strings.Repeat("a", 64)
	content := "# comment\n" + validHash + "  Feilian-Proxy-arm64.dmg\n" + strings.Repeat("b", 64) + " *dist/Feilian-Proxy-arm64.app.zip\n"
	got, err := parseSHA256Sums(content, "Feilian-Proxy-arm64.dmg")
	if err != nil || got != validHash {
		t.Fatalf("got (%q, %v)", got, err)
	}
	got, err = parseSHA256Sums(content, "Feilian-Proxy-arm64.app.zip")
	if err != nil || got != strings.Repeat("b", 64) {
		t.Fatalf("got (%q, %v)", got, err)
	}
	if _, err := parseSHA256Sums(content, "missing.dmg"); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestUpdaterCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/zbl-jerry/feilian-proxy/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.2.0",
			Name:    "v0.2.0 UI 重构与自动更新",
			Body:    "- 全新界面\n- 支持自更新",
			HTMLURL: "https://github.com/zbl-jerry/feilian-proxy/releases/tag/v0.2.0",
			Assets: []githubAsset{
				{Name: "Feilian-Proxy-arm64.dmg", BrowserDownloadURL: "https://github.com/zbl-jerry/feilian-proxy/releases/download/v0.2.0/Feilian-Proxy-arm64.dmg", Size: 1024},
				{Name: "SHA256SUMS", BrowserDownloadURL: "https://github.com/zbl-jerry/feilian-proxy/releases/download/v0.2.0/SHA256SUMS", Size: 96},
			},
		})
	}))
	defer srv.Close()

	u := &Updater{CurrentVersion: "0.1.2", APIBase: srv.URL, HTTPClient: srv.Client()}
	info, newer, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !newer || info.Version != "0.2.0" || info.AssetName != "Feilian-Proxy-arm64.dmg" || info.ChecksumURL == "" {
		t.Fatalf("unexpected release info: newer=%v info=%+v", newer, info)
	}

	u.CurrentVersion = "0.2.0"
	_, newer, err = u.Check(context.Background())
	if err != nil || newer {
		t.Fatalf("expected up-to-date, got newer=%v err=%v", newer, err)
	}
}

func TestUpdaterValidateURL(t *testing.T) {
	u := &Updater{}
	if err := u.validateURL("https://github.com/zbl-jerry/feilian-proxy/releases/download/v0.2.0/a.dmg"); err != nil {
		t.Fatal(err)
	}
	if err := u.validateURL("https://objects.githubusercontent.com/foo"); err != nil {
		t.Fatal(err)
	}
	if err := u.validateURL("http://github.com/foo"); err == nil {
		t.Fatal("expected https requirement")
	}
	if err := u.validateURL("https://evil.example.com/a.dmg"); err == nil {
		t.Fatal("expected untrusted host rejection")
	}
}

func makeFakeApp(t *testing.T, dir, version, bundleID string) string {
	t.Helper()
	app := filepath.Join(dir, expectedAppName)
	macos := filepath.Join(app, "Contents", "MacOS")
	if err := os.MkdirAll(macos, 0755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + bundleID + `</string><key>CFBundleShortVersionString</key><string>` + version + `</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(macos, expectedBinaryName)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho "+version+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestUpdaterInstallZipEndToEnd(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	root := t.TempDir()
	installedDir := filepath.Join(root, "Applications")
	if err := os.MkdirAll(installedDir, 0755); err != nil {
		t.Fatal(err)
	}
	currentApp := makeFakeApp(t, installedDir, "0.1.2", expectedBundleID)

	buildDir := filepath.Join(root, "build")
	newApp := makeFakeApp(t, buildDir, "0.2.0", expectedBundleID)
	zipPath := filepath.Join(root, "Feilian-Proxy-arm64.app.zip")
	if out, err := exec.Command("ditto", "-ck", "--keepParent", newApp, zipPath).CombinedOutput(); err != nil {
		t.Fatalf("ditto zip failed: %v %s", err, out)
	}
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipBytes)
	sumHex := hex.EncodeToString(sum[:])

	badSum := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS":
			if badSum {
				_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  Feilian-Proxy-arm64.app.zip\n"))
				return
			}
			_, _ = w.Write([]byte(sumHex + "  Feilian-Proxy-arm64.app.zip\n"))
		case "/Feilian-Proxy-arm64.app.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u := &Updater{
		CurrentVersion: "0.1.2",
		HTTPClient:     srv.Client(),
		AppBundlePath:  currentApp,
		AllowInsecure:  true,
	}
	rel := &ReleaseInfo{
		Version:     "0.2.0",
		AssetName:   "Feilian-Proxy-arm64.app.zip",
		AssetURL:    srv.URL + "/Feilian-Proxy-arm64.app.zip",
		AssetSize:   int64(len(zipBytes)),
		ChecksumURL: srv.URL + "/SHA256SUMS",
	}

	// Verify checksum mismatch is rejected without touching installed app.
	badSum = true
	if err := u.Install(context.Background(), rel, nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum error, got %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(currentApp, "Contents", "Info.plist"))
	if !strings.Contains(string(raw), "0.1.2") {
		t.Fatal("existing app modified after checksum mismatch")
	}

	// Verify valid update atomically replaces the bundle.
	badSum = false
	var sawProgress bool
	if err := u.Install(context.Background(), rel, func(p UpdateProgress) {
		if p.Stage == "installing" {
			sawProgress = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !sawProgress {
		t.Fatal("expected progress callbacks")
	}
	raw, err = os.ReadFile(filepath.Join(currentApp, "Contents", "Info.plist"))
	if err != nil || !strings.Contains(string(raw), "0.2.0") {
		t.Fatalf("app not updated: %v %s", err, raw)
	}
}
