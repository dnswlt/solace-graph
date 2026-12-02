package commands

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/dnswlt/solace-graph/internal/graph"
	"github.com/dnswlt/solace-graph/internal/maven"
	"github.com/dnswlt/solace-graph/internal/spring"
)

// Collect extracts bindings from all Spring Boot applications found under the given roots
// and writes them as JSON to out. Each Maven module with a Spring Boot main class
// (identified by its GAV) contributes one application, whose context also includes the
// configuration of the library modules on its runtime classpath. If two distinct modules
// declare the same GAV, the first wins and the collision is logged.
func Collect(out io.Writer, args []string) error {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	var excludeProfileFlags multiFlag
	var excludeAppFlags multiFlag
	fs.Var(&excludeProfileFlags, "exclude-profile", "regex matched against profile suffixes to exclude (repeatable), e.g. -exclude-profile 'dev|test'")
	fs.Var(&excludeAppFlags, "exclude-app", "regex matched against application names to exclude (repeatable), e.g. -exclude-app 'test-.*'")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: collect [-exclude-profile <regex>]... [-exclude-app <regex>]... <root> [<root>...]")
	}

	excludeProfiles := make([]*regexp.Regexp, len(excludeProfileFlags))
	for i, s := range excludeProfileFlags {
		re, err := regexp.Compile(s)
		if err != nil {
			return fmt.Errorf("invalid -exclude-profile %q: %v", s, err)
		}
		excludeProfiles[i] = re
	}

	excludeApps := make([]*regexp.Regexp, len(excludeAppFlags))
	for i, s := range excludeAppFlags {
		re, err := regexp.Compile(s)
		if err != nil {
			return fmt.Errorf("invalid -exclude-app %q: %v", s, err)
		}
		excludeApps[i] = re
	}

	mods, err := maven.Scan(fs.Args())
	if err != nil {
		return fmt.Errorf("maven.Scan: %v", err)
	}

	isApp := bootAppDetector()
	excluded := func(m *maven.Module) bool { return matchesAny(excludeApps, m.ArtifactId) }

	appMap := make(map[string]*graph.Application)
	appDirs := make(map[string]string) // GAV key -> module directory, for duplicate reporting
	var keys []string
	attached := make(map[*maven.Module]bool) // libraries loaded by some application

	for _, m := range mods.All {
		if app, err := isApp(m); err != nil {
			return err
		} else if !app {
			continue
		}
		dirs, libs, err := contextDirs(mods, m, isApp, excluded)
		if err != nil {
			return err
		}
		for _, lib := range libs {
			attached[lib] = true
		}
		if excluded(m) || len(dirs) == 0 {
			continue
		}
		if len(libs) > 0 {
			slog.Debug("collect: loading library configuration into application",
				"app", m.Key(), "libraries", moduleKeys(libs))
		}

		bindings, err := readBindings(mods, m, dirs, excludeProfiles)
		if err != nil {
			return err
		}
		if len(bindings) == 0 {
			continue
		}
		spring.LogUnresolvedPlaceholders(m.Dir, bindings)

		if kept, ok := appDirs[m.Key()]; ok {
			slog.Warn("collect: duplicate application GAV; keeping the first, skipping",
				"gav", m.Key(), "kept", kept, "skipped", m.Dir)
			continue
		}
		appDirs[m.Key()] = m.Dir
		appMap[m.Key()] = &graph.Application{
			GAV:      m.GAV,
			Files:    dirs,
			Bindings: bindings,
		}
		keys = append(keys, m.Key())
	}

	// A library's bindings only exist inside an application that loads its
	// configuration. Report the ones no scanned application depends on.
	for _, m := range mods.All {
		if m.ResourcesDir == "" || attached[m] || excluded(m) {
			continue
		}
		if app, err := isApp(m); err != nil {
			return err
		} else if app {
			continue
		}
		bindings, err := readBindings(mods, m, []string{m.ResourcesDir}, excludeProfiles)
		if err != nil {
			return err
		}
		if len(bindings) > 0 {
			slog.Warn("collect: dropping bindings of library that no application depends on",
				"library", m.Key(), "bindings", len(bindings), "dir", m.ResourcesDir)
		}
	}

	sort.Strings(keys)
	var apps []graph.Application
	for _, key := range keys {
		app := appMap[key]
		app.Sort()
		apps = append(apps, *app)
	}

	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(apps)
}

// bootAppDetector returns a cached check of whether a module is a Spring Boot
// application, i.e. has a main class in its main sources.
func bootAppDetector() func(*maven.Module) (bool, error) {
	cache := make(map[*maven.Module]bool)
	return func(m *maven.Module) (bool, error) {
		if app, ok := cache[m]; ok {
			return app, nil
		}
		app, err := spring.HasBootMainClass(
			filepath.Join(m.Dir, "src", "main", "java"),
			filepath.Join(m.Dir, "src", "main", "kotlin"))
		if err != nil {
			return false, fmt.Errorf("detecting main class of %s: %v", m.Key(), err)
		}
		cache[m] = app
		return app, nil
	}
}

// contextDirs returns the resource directories that make up app's context: its own,
// followed by those of the library modules on its runtime classpath (libs). Libraries
// are loaded wholesale, whether the application imports their configuration
// (spring.config.import) or loads it by other means (e.g. an EnvironmentPostProcessor).
// Other applications on the classpath and excluded modules are left out.
func contextDirs(mods *maven.Modules, app *maven.Module, isApp func(*maven.Module) (bool, error),
	excluded func(*maven.Module) bool) (dirs []string, libs []*maven.Module, err error) {
	if app.ResourcesDir != "" {
		dirs = append(dirs, app.ResourcesDir)
	}
	for _, m := range mods.Classpath(app)[1:] {
		if m.ResourcesDir == "" || excluded(m) {
			continue
		}
		if other, err := isApp(m); err != nil {
			return nil, nil, err
		} else if other {
			continue
		}
		dirs = append(dirs, m.ResourcesDir)
		libs = append(libs, m)
	}
	return dirs, libs, nil
}

// readBindings reads the context made of dirs, resolving imports against m's classpath,
// and extracts its bindings.
func readBindings(mods *maven.Modules, m *maven.Module, dirs []string, excludeProfiles []*regexp.Regexp) ([]spring.StreamBinding, error) {
	resolve := func(location string) (string, bool) { return mods.ResolveResource(m, location) }
	props, err := spring.ReadApplicationProperties(dirs, resolve, excludeProfiles)
	if err != nil {
		return nil, fmt.Errorf("reading application properties for %s: %v", m.Key(), err)
	}
	return spring.StreamBindings(props), nil
}

func moduleKeys(ms []*maven.Module) []string {
	keys := make([]string, len(ms))
	for i, m := range ms {
		keys[i] = m.Key()
	}
	return keys
}

func matchesAny(patterns []*regexp.Regexp, s string) bool {
	for _, re := range patterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}
