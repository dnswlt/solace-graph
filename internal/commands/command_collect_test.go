package commands

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dnswlt/solace-graph/internal/graph"
)

// TestCollectFoldsLibrariesIntoApplications builds:
//
//	app         Spring Boot application; depends on lib, other-app, and (test scope) testlib
//	lib         library whose config app loads (not via spring.config.import)
//	other-app   another application on app's classpath: collected on its own, not folded
//	testlib     library app only uses in tests: not on the runtime classpath
//	orphan      library no application depends on: its bindings are dropped
func TestCollectFoldsLibrariesIntoApplications(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pom := func(artifactId, deps string) string {
		return `<project><groupId>com.example</groupId><artifactId>` + artifactId +
			`</artifactId><version>1.0</version><dependencies>` + deps + `</dependencies></project>`
	}
	dep := func(artifactId, scope string) string {
		return `<dependency><groupId>com.example</groupId><artifactId>` + artifactId +
			`</artifactId><scope>` + scope + `</scope></dependency>`
	}
	binding := func(name, dest string) string {
		return "spring.cloud.stream.bindings." + name + ".destination: " + dest + "\n"
	}
	mainClass := "@SpringBootApplication\npublic class App {\n    public static void main(String[] args) {}\n}\n"

	write("app/pom.xml", pom("app", dep("lib", "")+dep("other-app", "")+dep("testlib", "test")))
	write("app/src/main/java/App.java", mainClass)
	write("app/src/main/resources/application.yml", "stage: ${STAGE}\n"+
		"spring.cloud.stream.default-binder: sol\nspring.cloud.stream.binders.sol.type: solace\n")

	write("lib/pom.xml", pom("lib", ""))
	write("lib/src/main/resources/application-lib-default.yml", binding("libOut-out-0", "lib/${stage}/events"))

	write("other-app/pom.xml", pom("other-app", ""))
	write("other-app/src/main/java/App.java", mainClass)
	write("other-app/src/main/resources/application.yml", binding("otherIn-in-0", "lib/*/events")+
		"spring.cloud.stream.default-binder: sol\nspring.cloud.stream.binders.sol.type: solace\n")

	write("testlib/pom.xml", pom("testlib", ""))
	write("testlib/src/main/resources/application.yml", binding("testOut-out-0", "test/events"))

	write("orphan/pom.xml", pom("orphan", ""))
	write("orphan/src/main/resources/application.yml", binding("orphanOut-out-0", "orphan/events"))

	var out bytes.Buffer
	if err := Collect(&out, []string{root}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var apps []graph.Application
	if err := json.Unmarshal(out.Bytes(), &apps); err != nil {
		t.Fatalf("decoding output: %v", err)
	}

	got := make(map[string][]string) // artifactId -> "bindingName destination binderType"
	for _, a := range apps {
		for _, b := range a.Bindings {
			got[a.GAV.ArtifactId] = append(got[a.GAV.ArtifactId],
				b.BindingName+" "+b.Destination+" "+b.BinderType)
		}
	}
	want := map[string][]string{
		// lib's binding resolves against app's properties and uses app's binder.
		"app":       {"libOut-out-0 lib/${STAGE}/events solace"},
		"other-app": {"otherIn-in-0 lib/*/events solace"},
	}
	if len(got) != len(want) {
		t.Errorf("applications = %v, want %v", got, want)
	}
	for name, w := range want {
		if !slices.Equal(got[name], w) {
			t.Errorf("%s bindings = %q, want %q", name, got[name], w)
		}
	}
}
