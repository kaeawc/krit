.PHONY: build test vet lint lint-rules fix schema clean bench integration integration-ci playground ci regression daemon-verify corpus-snapshot corpus-precision corpus-bench fir-validate fir-jar test-fanotify all install install-completions watch prepush hooks perf-guard

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS = -s -w -X main.version=$(VERSION)

build:
	go build -ldflags "$(LDFLAGS)" -o krit ./cmd/krit/
	go build -ldflags "$(LDFLAGS)" -o krit-lsp ./cmd/krit-lsp/
	go build -ldflags "$(LDFLAGS)" -o krit-mcp ./cmd/krit-mcp/
	go build -ldflags "$(LDFLAGS)" -o krit-daemon ./cmd/krit-daemon/
	go build -ldflags "$(LDFLAGS)" -o krit-changelog ./cmd/krit-changelog/

# -timeout 30m: with a krit-fir jar present (make fir-jar), tests/parity
# runs its FIR end-to-end tests and takes ~11 minutes alone on a 4-vCPU
# machine, past go test's 10m default. CI's parity jobs use 30m too.
# scripts/go-test-timeout.sh reads GO_TEST_TIMEOUT from this line for the
# pre-push hook's and make integration's go test runs, so a package that
# passes make test cannot time out in them (#1988, #1962). KRIT_GO_TEST_TIMEOUT
# overrides it everywhere, e.g. KRIT_GO_TEST_TIMEOUT=45m on a slow machine;
# make test validates its value (including `make test GO_TEST_TIMEOUT=45m`)
# with the same script, which rejects a typo, 0 or a negative value instead
# of running go test without a timeout.
GO_TEST_TIMEOUT := 30m
test:
	timeout=$$(KRIT_GO_TEST_TIMEOUT='$(or $(KRIT_GO_TEST_TIMEOUT),$(GO_TEST_TIMEOUT))' bash scripts/go-test-timeout.sh) && bash scripts/go-test.sh ./... -count=1 -timeout "$$timeout"

fir-jar:
	bash scripts/build-dev-jar.sh krit-fir

vet:
	go vet ./...

# prepush runs the fast local mirror of CI over the files this branch changes
# (see scripts/pre-push.sh). `make hooks` installs .githooks/pre-push and
# .githooks/pre-commit for this clone and its worktrees, keeping any hook
# already installed (scripts/install-hooks.sh).
prepush:
	bash scripts/pre-push.sh

hooks:
	bash scripts/install-hooks.sh

# lint-rules enforces static gates against the rules package (all run
# inside TestRulesPackageHasNoCapabilityDrift via the shared Analyze pass):
#   - capability-declaration: ctx.Resolver / .Oracle() needs NeedsResolver / NeedsOracle
#   - concurrent-state: go/WaitGroup/MergeCollectors needs NeedsConcurrent
#   - fix-drift: Fix != FixNone requires an f.Fix assignment in the Check body
#   - opt-in-reason: DefaultActive: false requires an OptInReason classification
#   - java-support-coverage: rules declaring NeedsTypeInfo/NeedsResolver must
#     carry an explicit Java LanguageSupport entry (existing rules are
#     grandfathered; new ones must classify)
#   - fix-mode-mutual-exclusion: every registered rule must declare exactly
#     one fix mode (autofix XOR suggested), see docs/suggested-fixes.md
#   - build-info-reader: a resource rule whose check functions reach a
#     build-file helper (ruleslinter.BuildInfoHelpers) must implement
#     rules.ResourceBuildInfoReader; resource-source and icon rules must not
#     reach one (type-checked call graph in internal/ruleslinter/buildinfo.go,
#     run over api.Registry by TestRulesPackageReadersDeclareBuildInfo in
#     internal/rules)
lint-rules:
	go test ./internal/ruleslinter/ -run 'TestRulesPackageHasNoCapabilityDrift|TestRulesPackageHasNoNewAdHocCaches|TestRulesPackageHasOptInReasons|TestRulesPackageHasNoDefensiveContextGuards|TestAnalyzeBuildInfoReach' -count=1
	go test ./internal/rules/ -run 'TestRulesWithTypeInfoDeclareExplicitJavaSupport|TestRegistryFixModeIsValid|TestRegistryFixModeIsObservable|TestRulesPackageReadersDeclareBuildInfo' -count=1

lint: build
	./krit --no-fir .

fix: build
	./krit --no-fir --fix .

schema: build
	./krit --generate-schema > schemas/krit-config.schema.json

clean:
	rm -f krit krit-lsp krit-mcp krit-daemon krit-changelog

bench:
	go test ./internal/... -bench=. -benchmem -count=3 -timeout 120s

integration: build
	bash scripts/integration-test.sh

# CI variant: the `test` job already runs every Go test package, so this only
# compiles them (keeping the shared Go build cache complete) and runs the
# binary, playground, and CLI/LSP/MCP end-to-end checks.
integration-ci: build
	KRIT_INTEGRATION_SKIP_GO_TESTS=1 bash scripts/integration-test.sh

playground: build
	./krit --no-fir -f json playground/kotlin-webservice/ | head -20
	./krit --no-fir -f json playground/android-app/ | head -20

regression: build
	bash scripts/regression-check.sh

# daemon-verify runs the divergence harness unit suite, which is the
# correctness oracle for the daemon's resident-cache path. When daemon
# strict-verify mode lands it will also drive the harness across the
# fixture tree and any opt-in corpus pointed at by KRIT_CORPUS_DIR.
daemon-verify:
	go test ./internal/daemon/ -run 'TestCompare|TestDiff' -count=1

# corpus-snapshot detects per-rule finding drift in the reference corpora.
corpus-snapshot: build
	go run ./internal/devtools/corpusprecision

# corpus-precision reports triaged precision and label coverage by rule.
corpus-precision: build
	go run ./internal/devtools/corpusprecision --precision

# corpus-bench clones the pinned public corpus (tests/corpus/repos.json) into
# $KRIT_CORPUS_ROOT (default ~/.krit/corpus) and records completion, wall
# time, memory, syntax-error files, project-model detection and findings.
corpus-bench: build
	go run ./internal/devtools/corpusbench -fetch -out corpus-out $(CORPUS_ARGS)

# perf-guard (#1657) times krit at the merge-base with origin/main and at the
# working tree side by side, on pinned corpora and a synthetic Android
# project, and fails on a regression or a super-linear phase. CI runs it on
# every pull request. See docs/perf.md "Performance regression guard".
perf-guard:
	bash scripts/perf-guard.sh

# Opt-in external corpora and prepared Gradle models are discovered by the harness.
fir-validate:
	go build -o krit ./cmd/krit/
	go run ./internal/devtools/corpusprecision --fir-compare --fir-require-model

ci: build vet test integration regression daemon-verify

# test-fanotify exercises the Linux-only fanotify watcher backend
# inside a Docker container with CAP_SYS_ADMIN. macOS / Windows
# developers can't run fanotify locally — this target gives them a
# kernel that supports FAN_REPORT_DFID_NAME (Linux 5.17+). The
# --security-opt unconfined arg is needed so the apparmor profile
# Docker Desktop ships doesn't block fanotify_init.
#
# --tmpfs /tmp is critical: Docker's default /tmp is on overlayfs,
# which doesn't implement the kernel's file-handle export hooks, so
# FAN_MARK_FILESYSTEM fails with EOPNOTSUPP. tmpfs does export
# handles, so t.TempDir() (which uses /tmp) lands on a filesystem
# fanotify can actually mark.
test-fanotify:
	docker build -f Dockerfile.fanotify -t krit-fanotify-test .
	docker run --rm \
		--cap-add=SYS_ADMIN \
		--cap-add=DAC_READ_SEARCH \
		--security-opt apparmor=unconfined \
		--tmpfs /tmp:exec \
		krit-fanotify-test

DESTDIR ?=

install: build
	install -d $(DESTDIR)/usr/local/bin
	install -m 755 krit $(DESTDIR)/usr/local/bin/krit
	install -m 755 krit-lsp $(DESTDIR)/usr/local/bin/krit-lsp
	install -m 755 krit-mcp $(DESTDIR)/usr/local/bin/krit-mcp
	install -m 755 krit-daemon $(DESTDIR)/usr/local/bin/krit-daemon

install-completions:
	install -d $(HOME)/.local/share/bash-completion/completions
	install -m 644 scripts/completions/krit.bash $(HOME)/.local/share/bash-completion/completions/krit
	install -d $(HOME)/.local/share/zsh/site-functions
	install -m 644 scripts/completions/krit.zsh $(HOME)/.local/share/zsh/site-functions/_krit
	install -d $(HOME)/.config/fish/completions
	install -m 644 scripts/completions/krit.fish $(HOME)/.config/fish/completions/krit.fish

watch:
	@echo "Watching for changes... (requires fswatch)"
	@fswatch -o internal/ cmd/ | xargs -n1 -I{} make test 2>/dev/null || \
		echo "Install fswatch: brew install fswatch"

all: build vet test
