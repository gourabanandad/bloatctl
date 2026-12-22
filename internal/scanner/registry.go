package scanner

import "path"

// RuleKind distinguishes project-local artifacts from shared user caches.
type RuleKind string

const (
	// ProjectArtifact is a directory produced inside a project (for example
	// node_modules). It is flagged only after the configured idle period.
	ProjectArtifact RuleKind = "project"
	// GlobalCache is a shared tool cache below the home directory. It is always
	// eligible for cleanup regardless of age.
	GlobalCache RuleKind = "global"
)

type matchKind int

const (
	matchName matchKind = iota
	matchPath
	matchGlob
)

// Rule describes one recognizable developer junk directory.
type Rule struct {
	ID           string
	Toolchain    string
	Description  string
	Kind         RuleKind
	AgeSensitive bool

	matcher matchKind
	pattern string
}

// Pattern returns the directory name (project rules) or home-relative path or
// glob (global rules) used by this rule.
func (r Rule) Pattern() string { return r.pattern }

// Registry indexes built-in detection rules.
type Registry struct {
	rules []Rule
	names map[string]Rule
	exact map[string]Rule
	globs []Rule
}

// NewRegistry returns the built-in developer junk registry.
func NewRegistry() *Registry {
	registry := &Registry{
		names: make(map[string]Rule),
		exact: make(map[string]Rule),
	}
	for _, rule := range builtinRules() {
		registry.rules = append(registry.rules, rule)
		switch rule.matcher {
		case matchName:
			registry.names[rule.pattern] = rule
		case matchPath:
			registry.exact[rule.pattern] = rule
		case matchGlob:
			registry.globs = append(registry.globs, rule)
		}
	}
	return registry
}

// Rules returns a copy of every registered rule.
func (r *Registry) Rules() []Rule {
	return append([]Rule(nil), r.rules...)
}

// Match checks a directory path. relSlash is slash-separated and relative to
// the user's home; base is the directory's base name; depth is the number of
// path components below home.
//
// Global rules take precedence. Project-name rules apply only at depth >= 2 so
// that home-level directories such as ~/.gradle or ~/build are never mistaken
// for a project's own artifact.
func (r *Registry) Match(relSlash, base string, depth int) (Rule, bool) {
	if rule, ok := r.exact[relSlash]; ok {
		return rule, true
	}
	for _, rule := range r.globs {
		if matched, err := path.Match(rule.pattern, relSlash); err == nil && matched {
			return rule, true
		}
	}
	if depth >= 2 {
		if rule, ok := r.names[base]; ok {
			return rule, true
		}
	}
	return Rule{}, false
}

func projectRule(id, name, toolchain, description string) Rule {
	return Rule{
		ID:           id,
		Toolchain:    toolchain,
		Description:  description,
		Kind:         ProjectArtifact,
		AgeSensitive: true,
		matcher:      matchName,
		pattern:      name,
	}
}

func globalPathRule(id, relPath, toolchain, description string) Rule {
	return Rule{
		ID:          id,
		Toolchain:   toolchain,
		Description: description,
		Kind:        GlobalCache,
		matcher:     matchPath,
		pattern:     relPath,
	}
}

func globalGlobRule(id, glob, toolchain, description string) Rule {
	return Rule{
		ID:          id,
		Toolchain:   toolchain,
		Description: description,
		Kind:        GlobalCache,
		matcher:     matchGlob,
		pattern:     glob,
	}
}

// builtinRules contains project-level artifacts (age gated) and shared global
// caches (always eligible). Paths are relative to the user's home directory.
func builtinRules() []Rule {
	rules := []Rule{
		// Project-local directories. These are matched by base name below home.
		projectRule("node-modules", "node_modules", "JavaScript / Node.js", "Installed npm dependencies"),
		projectRule("next-cache", ".next", "JavaScript / Node.js", "Next.js build output and cache"),
		projectRule("nuxt-cache", ".nuxt", "JavaScript / Node.js", "Nuxt build output and cache"),
		projectRule("svelte-kit-cache", ".svelte-kit", "JavaScript / Node.js", "SvelteKit generated output"),
		projectRule("angular-cache", ".angular", "JavaScript / Node.js", "Angular CLI cache"),
		projectRule("turbo-cache", ".turbo", "JavaScript / Node.js", "Turborepo local cache"),
		projectRule("parcel-cache", ".parcel-cache", "JavaScript / Node.js", "Parcel bundler cache"),
		projectRule("expo-cache", ".expo", "JavaScript / Node.js", "Expo project cache"),
		projectRule("bower-components", "bower_components", "JavaScript / Node.js", "Legacy Bower dependencies"),
		projectRule("webpack-cache", ".webpack", "JavaScript / Node.js", "Webpack cache"),

		projectRule("dot-venv", ".venv", "Python", "Virtual environment"),
		projectRule("venv", "venv", "Python", "Virtual environment"),
		projectRule("pycache", "__pycache__", "Python", "Compiled Python bytecode"),
		projectRule("pytest-cache", ".pytest_cache", "Python", "pytest cache"),
		projectRule("mypy-cache", ".mypy_cache", "Python", "mypy type-check cache"),
		projectRule("ruff-cache", ".ruff_cache", "Python", "Ruff linter cache"),
		projectRule("tox-cache", ".tox", "Python", "tox test environments"),
		projectRule("nox-cache", ".nox", "Python", "nox test environments"),
		projectRule("hypothesis-cache", ".hypothesis", "Python", "Hypothesis example database"),
		projectRule("ipynb-checkpoints", ".ipynb_checkpoints", "Python", "Jupyter notebook checkpoints"),
		projectRule("eggs", ".eggs", "Python", "Legacy setuptools build output"),
		projectRule("htmlcov", "htmlcov", "Python", "Coverage HTML report"),

		projectRule("project-gradle", ".gradle", "JVM (Java / Kotlin / Scala)", "Project Gradle cache"),
		projectRule("kotlin-cache", ".kotlin", "JVM (Java / Kotlin / Scala)", "Kotlin compiler session cache"),
		projectRule("sbt-cache", ".sbt", "JVM (Java / Kotlin / Scala)", "sbt project cache"),
		projectRule("bloop-cache", ".bloop", "JVM (Java / Kotlin / Scala)", "Bloop build server output"),
		projectRule("metals-cache", ".metals", "JVM (Java / Kotlin / Scala)", "Metals IDE cache"),
		projectRule("bsp-cache", ".bsp", "JVM (Java / Kotlin / Scala)", "Build Server Protocol metadata"),

		projectRule("target", "target", "Rust / JVM", "Cargo target directory (also Maven target/)"),
		projectRule("vendor", "vendor", "Go / PHP / Ruby", "Vendored dependencies"),
		projectRule("dart-tool", ".dart_tool", "Dart / Flutter", "Dart and Flutter build cache"),
		projectRule("elixir-build", "_build", "Elixir", "Mix build output"),
		projectRule("elixir-deps", "deps", "Elixir", "Mix fetched dependencies"),

		projectRule("terraform", ".terraform", "Terraform", "Terraform provider and module cache"),
		projectRule("terragrunt-cache", ".terragrunt-cache", "Terraform", "Terragrunt working cache"),
		projectRule("cmake-debug", "cmake-build-debug", "C / C++ (CMake)", "CMake debug build directory"),
		projectRule("cmake-release", "cmake-build-release", "C / C++ (CMake)", "CMake release build directory"),
		projectRule("cocoapods", "Pods", "CocoaPods / Swift", "CocoaPods dependencies"),
		projectRule("swift-build", ".build", "CocoaPods / Swift", "Swift Package Manager build output"),
		projectRule("dist", "dist", "Build outputs", "Generic distribution build output"),
		projectRule("build", "build", "Build outputs", "Generic build output"),

		// Shared caches below the home directory. These are always eligible.
		globalPathRule("pip-cache", ".cache/pip", "Python", "pip wheel and HTTP cache"),
		globalPathRule("uv-cache", ".cache/uv", "Python", "uv package cache"),
		globalPathRule("poetry-cache", ".cache/pypoetry", "Python", "Poetry cache"),
		globalPathRule("pre-commit-cache", ".cache/pre-commit", "Python", "pre-commit hook environments"),

		globalPathRule("npm-cache", ".npm", "JavaScript / Node.js", "npm package cache"),
		globalPathRule("yarn-cache", ".cache/yarn", "JavaScript / Node.js", "Yarn cache"),
		globalPathRule("yarn-berry-cache", ".yarn/berry/cache", "JavaScript / Node.js", "Yarn Berry global cache"),
		globalPathRule("yarn-classic-cache", ".yarn/cache", "JavaScript / Node.js", "Yarn cache directory"),
		globalPathRule("pnpm-store", ".pnpm-store", "JavaScript / Node.js", "pnpm content-addressable store"),
		globalPathRule("pnpm-xdg-store", ".local/share/pnpm/store", "JavaScript / Node.js", "pnpm XDG store"),
		globalPathRule("node-gyp-cache", ".cache/node-gyp", "JavaScript / Node.js", "node-gyp header cache"),
		globalPathRule("typescript-cache", ".cache/typescript", "JavaScript / Node.js", "TypeScript download cache"),
		globalPathRule("bun-cache", ".bun/install/cache", "JavaScript / Node.js", "Bun package cache"),

		globalPathRule("playwright-browsers", ".cache/ms-playwright", "Browser automation", "Playwright browser downloads"),
		globalPathRule("cypress-cache", ".cache/Cypress", "Browser automation", "Cypress binary cache"),
		globalPathRule("puppeteer-cache", ".cache/puppeteer", "Browser automation", "Puppeteer browser downloads"),
		globalPathRule("selenium-cache", ".cache/selenium", "Browser automation", "Selenium driver cache"),
		globalPathRule("electron-cache", ".cache/electron", "Electron", "Electron download cache"),

		globalPathRule("cargo-registry", ".cargo/registry", "Rust", "Cargo crate registry cache"),
		globalPathRule("cargo-git-checkouts", ".cargo/git/checkouts", "Rust", "Cargo git dependency checkouts"),

		globalPathRule("go-mod-cache", "go/pkg/mod", "Go", "Go module download cache"),
		globalPathRule("go-build-cache", ".cache/go-build", "Go", "Go build and test cache"),
		globalPathRule("golangci-lint-cache", ".cache/golangci-lint", "Go", "golangci-lint analysis cache"),
		globalPathRule("gopls-cache", ".cache/gopls", "Go", "gopls cache"),

		globalPathRule("gradle-caches", ".gradle/caches", "JVM (Java / Kotlin / Scala)", "Gradle dependency and build caches"),
		globalPathRule("maven-repository", ".m2/repository", "JVM (Java / Kotlin / Scala)", "Maven local repository"),
		globalPathRule("ivy-cache", ".ivy2/cache", "JVM (Java / Kotlin / Scala)", "Ivy dependency cache"),
		globalPathRule("coursier-cache", ".cache/coursier", "JVM (Java / Kotlin / Scala)", "Coursier artifact cache"),
		globalPathRule("kotlin-global-cache", ".kotlin/cache", "JVM (Java / Kotlin / Scala)", "Kotlin daemon cache"),
		globalPathRule("android-cache", ".android/cache", "JVM (Java / Kotlin / Scala)", "Android SDK download cache"),

		globalGlobRule("jetbrains-caches", ".cache/JetBrains/*", "JetBrains IDEs", "Per-version IDE caches (close IDEs before cleaning)"),
		globalGlobRule("android-studio-caches", ".cache/Google/AndroidStudio*", "JetBrains IDEs", "Android Studio caches"),

		globalPathRule("pub-cache", ".pub-cache", "Dart / Flutter", "Pub package cache"),

		globalPathRule("composer-cache", ".composer/cache", "PHP", "Composer cache"),
		globalPathRule("composer-xdg-cache", ".cache/composer", "PHP", "Composer XDG cache"),
		globalPathRule("phpstan-cache", ".cache/phpstan", "PHP", "PHPStan result cache"),
		globalPathRule("psalm-cache", ".cache/psalm", "PHP", "Psalm result cache"),

		globalPathRule("bundler-cache", ".bundle/cache", "Ruby", "Bundler gem cache"),

		globalPathRule("ccache-cache", ".cache/ccache", "C / C++", "ccache compiler cache"),
		globalPathRule("ccache-home", ".ccache", "C / C++", "ccache compiler cache"),
		globalPathRule("clangd-cache", ".cache/clangd", "C / C++", "clangd index cache"),

		globalPathRule("bazel-cache", ".cache/bazel", "Build tools", "Bazel cache"),
		globalPathRule("bazelisk-cache", ".cache/bazelisk", "Build tools", "Bazelisk download cache"),
		globalPathRule("deno-cache", ".cache/deno", "Deno", "Deno module cache"),
		globalPathRule("zig-cache", ".cache/zig", "Zig", "Zig global cache"),
		globalPathRule("terraform-plugin-cache", ".terraform.d/plugin-cache", "Terraform", "Terraform provider plugin cache"),

		globalPathRule("huggingface-cache", ".cache/huggingface/hub", "Machine learning", "Hugging Face model cache"),
		globalPathRule("torch-cache", ".cache/torch", "Machine learning", "PyTorch model and hub cache"),
		globalPathRule("kagglehub-cache", ".cache/kagglehub", "Machine learning", "KaggleHub dataset cache"),
		globalPathRule("tensorflow-cache", ".cache/tensorflow", "Machine learning", "TensorFlow cache"),

		globalPathRule("xcode-derived-data", "Library/Developer/Xcode/DerivedData", "Xcode", "Xcode derived data"),
	}
	return rules
}
