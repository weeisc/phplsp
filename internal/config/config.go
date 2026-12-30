package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// PHPVersion represents a major.minor PHP target version.
type PHPVersion struct {
	Major int
	Minor int
}

var (
	PHP80 = PHPVersion{Major: 8, Minor: 0}
	PHP81 = PHPVersion{Major: 8, Minor: 1}
	PHP82 = PHPVersion{Major: 8, Minor: 2}
	PHP83 = PHPVersion{Major: 8, Minor: 3}
	PHP84 = PHPVersion{Major: 8, Minor: 4}
)

func (v PHPVersion) String() string {
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

func (v PHPVersion) LessThan(other PHPVersion) bool {
	if v.Major != other.Major {
		return v.Major < other.Major
	}
	return v.Minor < other.Minor
}

// Config holds server runtime settings derived from initializationOptions and composer.json.
type Config struct {
	PHPVersion           PHPVersion
	RootPath             string
	PSR4                 map[string][]string // normalized namespace prefix (ending with \) -> absolute dirs
	Classmap             map[string]string   // lowercase FQN -> absolute .php file path (from vendor/composer)
	IndexVendor          bool
	IndexExclude         []string
	IndexProgress        bool
	WorkspaceDiagnostics bool
}

func Default() Config {
	return Config{
		PHPVersion:           PHP83,
		WorkspaceDiagnostics: true,
		IndexExclude:         []string{"**/.scratch/**"},
		PSR4:                 make(map[string][]string),
		Classmap:             make(map[string]string),
	}
}

type InitOptions struct {
	IndexExclude         []string `json:"indexExclude"`
	PHPVersion           string   `json:"phpVersion,omitempty"`
	IndexVendor          *bool    `json:"indexVendor,omitempty"`
	IndexProgress        bool     `json:"indexProgress,omitempty"`
	WorkspaceDiagnostics *bool    `json:"workspaceDiagnostics,omitempty"`
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)`)

// ParseVersion extracts major.minor from strings like "8.1", "^8.2", ">=8.1 <8.4", "~8.3.0".
func ParseVersion(raw string) (PHPVersion, bool) {
	m := versionRe.FindStringSubmatch(raw)
	if len(m) < 3 {
		return PHPVersion{}, false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return PHPVersion{}, false
	}
	return PHPVersion{Major: major, Minor: minor}, true
}

// URIToPath converts a file:// URI into a local filesystem path.
func URIToPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), true
}

// PathToURI converts a local filesystem path into a normalized file:// URI.
func PathToURI(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	slash := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(slash) >= 2 && slash[1] == ':' {
		slash = "/" + strings.ToLower(string(slash[0])) + slash[1:]
	}
	u := url.URL{Scheme: "file", Path: slash}
	return u.String()
}

type composerFile struct {
	Require struct {
		PHP string `json:"php"`
	} `json:"require"`
	Config struct {
		Platform struct {
			PHP string `json:"php"`
		} `json:"platform"`
	} `json:"config"`
	Autoload struct {
		PSR4 map[string]json.RawMessage `json:"psr-4"`
	} `json:"autoload"`
	AutoloadDev struct {
		PSR4 map[string]json.RawMessage `json:"psr-4"`
	} `json:"autoload-dev"`
}

// Load builds Config from workspace rootURI and optional LSP initializationOptions.
func Load(rootURI string, initRaw json.RawMessage) Config {
	cfg := Default()
	if rootPath, ok := URIToPath(rootURI); ok {
		cfg.RootPath = rootPath
		loadComposer(rootPath, &cfg)
		LoadVendorAutoload(rootPath, cfg.PSR4, cfg.Classmap)
	}

	if len(initRaw) > 0 {
		var opts InitOptions
		if err := json.Unmarshal(initRaw, &opts); err == nil {
			cfg.IndexProgress = opts.IndexProgress
			if opts.IndexExclude != nil {
				cfg.IndexExclude = opts.IndexExclude
			}
			if opts.WorkspaceDiagnostics != nil {
				cfg.WorkspaceDiagnostics = *opts.WorkspaceDiagnostics
			}
			if opts.PHPVersion != "" {
				if v, ok := ParseVersion(opts.PHPVersion); ok {
					cfg.PHPVersion = v
				}
			}
			if opts.IndexVendor != nil {
				cfg.IndexVendor = *opts.IndexVendor
			}
		}
	}
	return cfg
}

func loadComposer(rootPath string, cfg *Config) {
	data, err := os.ReadFile(filepath.Join(rootPath, "composer.json"))
	if err != nil {
		return
	}
	var c composerFile
	if err := json.Unmarshal(data, &c); err != nil {
		return
	}

	// Prefer config.platform.php over require.php when both are present.
	if v, ok := ParseVersion(c.Config.Platform.PHP); ok {
		cfg.PHPVersion = v
	} else if v, ok := ParseVersion(c.Require.PHP); ok {
		cfg.PHPVersion = v
	}

	mergePSR4(rootPath, c.Autoload.PSR4, cfg.PSR4)
	mergePSR4(rootPath, c.AutoloadDev.PSR4, cfg.PSR4)
}

func mergePSR4(rootPath string, src map[string]json.RawMessage, dst map[string][]string) {
	for prefix, raw := range src {
		normPrefix := strings.TrimLeft(prefix, `\`)
		if normPrefix != "" && !strings.HasSuffix(normPrefix, `\`) {
			normPrefix += `\`
		}
		var single string
		if err := json.Unmarshal(raw, &single); err == nil {
			dst[normPrefix] = append(dst[normPrefix], filepath.Join(rootPath, filepath.FromSlash(single)))
			continue
		}
		var multi []string
		if err := json.Unmarshal(raw, &multi); err == nil {
			for _, dir := range multi {
				dst[normPrefix] = append(dst[normPrefix], filepath.Join(rootPath, filepath.FromSlash(dir)))
			}
		}
	}
}
