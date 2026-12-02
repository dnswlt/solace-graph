package spring

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// mainMethodRe matches a Java main method declaration in any modifier order, including
// Java 25 instance main methods, or a top-level Kotlin main function.
var mainMethodRe = regexp.MustCompile(`\bvoid\s+main\s*\(|(?m)^\s*fun\s+main\s*\(`)

// bootMarkerRe matches what makes a class a Spring Boot entry point: the annotation, or
// starting Spring Boot explicitly (Java or Kotlin).
var bootMarkerRe = regexp.MustCompile(`@SpringBootApplication\b|\bSpringApplication\.run\b|\bSpringApplicationBuilder\b|\brunApplication\s*<`)

// HasBootMainClass reports whether any .java or .kt file under the given source
// directories (e.g. src/main/java) declares a Spring Boot main class. Missing
// directories are skipped. This tells deployable applications apart from libraries,
// whose configuration only takes effect inside an application that depends on them.
//
// Like Spring Boot's own main class lookup, it requires a main method: the file must
// declare one and be a Boot entry point (annotated @SpringBootApplication, or starting
// Spring Boot). The main method is what makes a module executable; a Boot marker alone
// also appears in shared startup helpers (e.g. a static start(Class, String[]) wrapper
// around SpringApplication.run) that live in libraries.
func HasBootMainClass(srcDirs ...string) (bool, error) {
	errFound := errors.New("found")
	for _, dir := range srcDirs {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if ext := filepath.Ext(path); ext != ".java" && ext != ".kt" {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if isBootMainClass(data) {
				return errFound
			}
			return nil
		})
		if errors.Is(err, errFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

// isBootMainClass reports whether a source file declares a main method and is a
// Spring Boot entry point. Plain substring checks rule out nearly every file before
// the (much slower) regexes run.
func isBootMainClass(data []byte) bool {
	if !bytes.Contains(data, []byte("main")) {
		return false
	}
	if !bytes.Contains(data, []byte("SpringBootApplication")) &&
		!bytes.Contains(data, []byte("SpringApplication")) &&
		!bytes.Contains(data, []byte("runApplication")) {
		return false
	}
	return mainMethodRe.Match(data) && bootMarkerRe.Match(data)
}
