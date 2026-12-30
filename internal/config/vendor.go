package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// Matches: 'App\\' => array($baseDir . '/app', $vendorDir . '/pkg/src'),
	vendorPSR4EntryRe = regexp.MustCompile(`'([^']+)'\s*=>\s*array\s*\(([^)]*)\)`)
	// Matches: 'Foo\\Bar' => $vendorDir . '/foo/bar/src/Bar.php',
	vendorMapEntryRe = regexp.MustCompile(`'([^']+)'\s*=>\s*\$(vendorDir|baseDir)\s*\.\s*'([^']+)'`)
	vendorDirExprRe  = regexp.MustCompile(`\$(vendorDir|baseDir)\s*\.\s*'([^']+)'`)
)

// VendorPSR4 maps normalized namespace prefixes (ending with '\') to absolute directories.
// VendorClassmap maps FQNs (no leading '\') to absolute PHP file paths.
func LoadVendorAutoload(rootPath string, psr4 map[string][]string, classmap map[string]string) (psr4Count, classmapCount int) {
	if rootPath == "" {
		return 0, 0
	}
	vendorDir := filepath.Join(rootPath, "vendor")
	composerDir := filepath.Join(vendorDir, "composer")

	if data, err := os.ReadFile(filepath.Join(composerDir, "autoload_psr4.php")); err == nil {
		psr4Count = parseVendorPSR4(string(data), rootPath, vendorDir, psr4)
	}
	if data, err := os.ReadFile(filepath.Join(composerDir, "autoload_classmap.php")); err == nil {
		classmapCount = parseVendorClassmap(string(data), rootPath, vendorDir, classmap)
	}
	return psr4Count, classmapCount
}

func parseVendorPSR4(src, baseDir, vendorDir string, dst map[string][]string) int {
	added := 0
	matches := vendorPSR4EntryRe.FindAllStringSubmatch(src, -1)
	for _, m := range matches {
		prefix := unescapePHPString(m[1])
		prefix = strings.TrimLeft(prefix, `\`)
		if prefix != "" && !strings.HasSuffix(prefix, `\`) {
			prefix += `\`
		}
		exprs := vendorDirExprRe.FindAllStringSubmatch(m[2], -1)
		for _, em := range exprs {
			root := vendorDir
			if em[1] == "baseDir" {
				root = baseDir
			}
			rel := unescapePHPString(em[2])
			dst[prefix] = append(dst[prefix], filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "/"))))
			added++
		}
	}
	return added
}

func parseVendorClassmap(src, baseDir, vendorDir string, dst map[string]string) int {
	added := 0
	matches := vendorMapEntryRe.FindAllStringSubmatch(src, -1)
	for _, m := range matches {
		fqn := strings.Trim(unescapePHPString(m[1]), `\`)
		root := vendorDir
		if m[2] == "baseDir" {
			root = baseDir
		}
		rel := unescapePHPString(m[3])
		dst[strings.ToLower(fqn)] = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
		added++
	}
	return added
}

func unescapePHPString(s string) string {
	s = strings.ReplaceAll(s, `\\`, `\`)
	s = strings.ReplaceAll(s, `\'`, `'`)
	return s
}
