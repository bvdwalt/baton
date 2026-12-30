package dotnet

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	sdkVersion      = regexp.MustCompile(`"version"\s*:\s*"((\d+)\.\d+)\.`)
	testingPlatform = regexp.MustCompile(`(?i)"runner"\s*:\s*"Microsoft\.Testing\.Platform"`)
)

func SDKEnvironment(folder string) (map[string]string, error) {
	file, version, major := wantedSDK(folder)
	if version == "" {
		return nil, nil
	}
	for _, root := range sdkRoots(major) {
		if _, err := os.Stat(filepath.Join(root, Name)); err != nil {
			continue
		}
		if installed, _ := filepath.Glob(filepath.Join(root, "sdk", version+".*")); len(installed) > 0 {
			return map[string]string{
				"DOTNET_ROOT": root,
				"PATH":        root + string(os.PathListSeparator) + os.Getenv("PATH"),
			}, nil
		}
	}
	return nil, fmt.Errorf("no .NET %s SDK found, which %s asks for", version, file)
}

func wantedSDK(folder string) (file, version, major string) {
	file, text := globalJSON(folder)
	if match := sdkVersion.FindStringSubmatch(text); match != nil {
		return file, match[1], match[2]
	}
	return file, "", ""
}

func usesTestingPlatform(folder string) bool {
	_, text := globalJSON(folder)
	return testingPlatform.MatchString(text)
}

func globalJSON(folder string) (file, text string) {
	for {
		file = filepath.Join(folder, "global.json")
		if text, err := os.ReadFile(file); err == nil {
			return file, string(text)
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return "", ""
		}
		folder = parent
	}
}

func sdkRoots(major string) []string {
	var roots []string
	if current, err := exec.LookPath(Name); err == nil {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			bin := filepath.Dir(resolved)
			roots = append(roots, bin, filepath.Join(filepath.Dir(bin), "libexec"))
		}
	}
	for _, brew := range []string{"/opt/homebrew/opt", "/usr/local/opt"} {
		roots = append(roots, filepath.Join(brew, "dotnet@"+major, "libexec"), filepath.Join(brew, "dotnet", "libexec"))
	}
	roots = append(roots, "/usr/local/share/dotnet", "/usr/share/dotnet")
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".dotnet"))
	}
	return roots
}

func Environ(variables map[string]string) []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		_, replaced := variables[name]
		return replaced
	})
	for name, value := range variables {
		env = append(env, name+"="+value)
	}
	return env
}
