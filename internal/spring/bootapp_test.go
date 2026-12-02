package spring

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHasBootMainClass(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) string {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return filepath.Dir(path)
	}
	annotated := write("annotated/com/example/App.java", `
@SpringBootApplication
public class App {
    public static void main(String[] args) { Launcher.start(App.class, args); }
}
`)
	runCall := write("run/com/example/Main.java", `
public class Main {
    static public void main(String[] args) { SpringApplication.run(Config.class, args); }
}
`)
	builder := write("builder/com/example/Main.java", `
public class Main {
    public static void main(final String... args) { new SpringApplicationBuilder(Config.class).run(args); }
}
`)
	kotlin := write("kotlin/com/example/App.kt", `
@SpringBootApplication
class App

fun main(args: Array<String>) {
    runApplication<App>(*args)
}
`)
	// A shared startup helper in a library: boots Spring for the caller, but has no
	// main method and so is no entry point.
	helper := write("helper/com/example/Launcher.java", `
public abstract class Launcher {
    public static void start(Class<?> applicationClass, String[] args) {
        SpringApplication.run(applicationClass, args);
    }
}
`)
	// A main method and a Boot marker in different files: neither is a main class.
	split := write("split/com/example/Tool.java", `
public class Tool { public static void main(String[] args) {} }
`)
	write("split/com/example/Config.java", "@SpringBootApplication\nclass Config {}\n")
	library := write("library/com/example/Lib.java", `
@Configuration
public class LibConfig {}
`)
	notSource := write("other/README.md", "@SpringBootApplication with public static void main(String[] args)\n")

	tests := []struct {
		name string
		dirs []string
		want bool
	}{
		{"annotation with main", []string{annotated}, true},
		{"SpringApplication.run in main", []string{runCall}, true},
		{"SpringApplicationBuilder in main", []string{builder}, true},
		{"kotlin", []string{kotlin}, true},
		{"startup helper without main", []string{helper}, false},
		{"main and marker in different files", []string{split}, false},
		{"library", []string{library}, false},
		{"non-source file", []string{notSource}, false},
		{"missing dir", []string{filepath.Join(root, "missing")}, false},
		{"second dir", []string{filepath.Join(root, "missing"), library, kotlin}, true},
	}
	for _, tt := range tests {
		got, err := HasBootMainClass(tt.dirs...)
		if err != nil {
			t.Fatalf("%s: HasBootMainClass: %v", tt.name, err)
		}
		if got != tt.want {
			t.Errorf("%s: HasBootMainClass = %v, want %v", tt.name, got, tt.want)
		}
	}
}
