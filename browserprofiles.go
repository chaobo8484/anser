package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ChromeProfile describes one local Chrome/Chromium profile whose cookies can
// be imported into the Anser web cookie jar.
type ChromeProfile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Browser        string `json:"browser"`
	ProfilePath    string `json:"profilePath"`
	CookieDBPath   string `json:"cookieDBPath"`
	UserDataDir    string `json:"userDataDir"`
	HasAppBoundKey bool   `json:"hasAppBoundKey,omitempty"`
}

// ChromeCookieImportResult summarizes one cookie import operation.
type ChromeCookieImportResult struct {
	ProfileName string `json:"profileName"`
	Total       int    `json:"total"`
	Imported    int    `json:"imported"`
	Skipped     int    `json:"skipped"`
	Failed      int    `json:"failed"`
	Warning     string `json:"warning,omitempty"`
}

// WebCookieSummary reports how much login state the proxy jar currently holds.
type WebCookieSummary struct {
	Total   int `json:"total"`
	Domains int `json:"domains"`
}

type chromeInstallation struct {
	Browser     string
	UserDataDir string
}

func chromeInstallations() []chromeInstallation {
	var out []chromeInstallation
	add := func(browser, dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		for _, existing := range out {
			if strings.EqualFold(existing.UserDataDir, dir) {
				return
			}
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return
		}
		out = append(out, chromeInstallation{Browser: browser, UserDataDir: dir})
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		if local != "" {
			add("Google Chrome", filepath.Join(local, "Google", "Chrome", "User Data"))
			add("Google Chrome Beta", filepath.Join(local, "Google", "Chrome Beta", "User Data"))
			add("Google Chrome Dev", filepath.Join(local, "Google", "Chrome Dev", "User Data"))
			add("Google Chrome Canary", filepath.Join(local, "Google", "Chrome SxS", "User Data"))
			add("Chromium", filepath.Join(local, "Chromium", "User Data"))
			add("Microsoft Edge", filepath.Join(local, "Microsoft", "Edge", "User Data"))
		}
	case "darwin":
		base := filepath.Join(home, "Library", "Application Support")
		add("Google Chrome", filepath.Join(base, "Google", "Chrome"))
		add("Google Chrome Beta", filepath.Join(base, "Google", "Chrome Beta"))
		add("Google Chrome Canary", filepath.Join(base, "Google", "Chrome Canary"))
		add("Chromium", filepath.Join(base, "Chromium"))
		add("Microsoft Edge", filepath.Join(base, "Microsoft Edge"))
	default:
		config := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
		if config == "" {
			config = filepath.Join(home, ".config")
		}
		add("Google Chrome", filepath.Join(config, "google-chrome"))
		add("Google Chrome Beta", filepath.Join(config, "google-chrome-beta"))
		add("Google Chrome Unstable", filepath.Join(config, "google-chrome-unstable"))
		add("Chromium", filepath.Join(config, "chromium"))
		add("Microsoft Edge", filepath.Join(config, "microsoft-edge"))
	}
	return out
}

func findChromeCookieDB(profileDir string) string {
	for _, candidate := range []string{
		filepath.Join(profileDir, "Network", "Cookies"),
		filepath.Join(profileDir, "Cookies"),
	} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func readChromeProfileName(profileDir, dirName string) string {
	if data, err := os.ReadFile(filepath.Join(profileDir, "Preferences")); err == nil {
		var prefs struct {
			Profile struct {
				Name string `json:"name"`
			} `json:"profile"`
		}
		if json.Unmarshal(data, &prefs) == nil {
			if name := strings.TrimSpace(prefs.Profile.Name); name != "" {
				return name
			}
		}
	}
	if dirName == "Default" {
		return "Default"
	}
	return dirName
}

func readChromeHasAppBoundKey(userDataDir string) bool {
	data, err := os.ReadFile(filepath.Join(userDataDir, "Local State"))
	if err != nil {
		return false
	}
	var state struct {
		OSCrypt struct {
			AppBoundEncryptedKey string `json:"app_bound_encrypted_key"`
		} `json:"os_crypt"`
	}
	if json.Unmarshal(data, &state) != nil {
		return false
	}
	return strings.TrimSpace(state.OSCrypt.AppBoundEncryptedKey) != ""
}

func listChromeProfiles() []ChromeProfile {
	var profiles []ChromeProfile
	for _, inst := range chromeInstallations() {
		entries, err := os.ReadDir(inst.UserDataDir)
		if err != nil {
			continue
		}
		var names []string
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			if name != "Default" && !strings.HasPrefix(name, "Profile ") {
				continue
			}
			profileDir := filepath.Join(inst.UserDataDir, name)
			if findChromeCookieDB(profileDir) == "" {
				continue
			}
			names = append(names, name)
		}
		sort.Slice(names, func(i, j int) bool {
			if names[i] == "Default" {
				return true
			}
			if names[j] == "Default" {
				return false
			}
			return names[i] < names[j]
		})
		hasAppBound := readChromeHasAppBoundKey(inst.UserDataDir)
		for _, dirName := range names {
			profileDir := filepath.Join(inst.UserDataDir, dirName)
			profiles = append(profiles, ChromeProfile{
				ID:             profileDir,
				Name:           readChromeProfileName(profileDir, dirName),
				Browser:        inst.Browser,
				ProfilePath:    profileDir,
				CookieDBPath:   findChromeCookieDB(profileDir),
				UserDataDir:    inst.UserDataDir,
				HasAppBoundKey: hasAppBound,
			})
		}
	}
	return profiles
}

// ListChromeProfiles discovers locally installed Chrome/Chromium profiles that
// contain a Cookies database. It never reads or returns cookie values.
func (s *WebPreviewService) ListChromeProfiles() ([]ChromeProfile, error) {
	return listChromeProfiles(), nil
}

// GetCookieSummary returns the number of cookies/domains currently stored in
// the proxy jar.
func (s *WebPreviewService) GetCookieSummary() WebCookieSummary {
	ensureWebProxy()
	if webProxyCookieJar == nil {
		return WebCookieSummary{}
	}
	return webProxyCookieJar.summary()
}

// ClearWebCookies removes all stored proxy cookies, or only cookies whose domain
// matches the given filter (for example "douyin.com").
func (s *WebPreviewService) ClearWebCookies(domainFilter string) int {
	ensureWebProxy()
	if webProxyCookieJar == nil {
		return 0
	}
	return webProxyCookieJar.clear(domainFilter)
}
