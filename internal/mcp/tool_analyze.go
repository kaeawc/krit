package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// analyzeArgs are the arguments for the analyze tool. Mode dispatches among
// code (single buffer), project (path-based aggregate), android (Android
// project files), and impact (rule noise count).
type analyzeArgs struct {
	Mode string `json:"mode"`

	// Common filters
	Rules    []string `json:"rules"`
	Severity string   `json:"severity"`

	// mode=code/impact (single buffer)
	Code string `json:"code"`
	Path string `json:"path"`

	// mode=project
	Paths  []string `json:"paths"`
	Config string   `json:"config"`
	Format string   `json:"format"`

	// mode=android
	ProjectPath string `json:"project_path"`
	Scope       string `json:"scope"`
}

func (s *Server) toolAnalyze(arguments json.RawMessage) ToolResult {
	var args analyzeArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return errorResult("invalid arguments: " + err.Error())
	}

	mode := args.Mode
	if mode == "" {
		mode = modeCode
	}

	switch mode {
	case modeCode:
		return s.analyzeCode(args)
	case modeProject:
		return s.analyzeProject(args)
	case modeAndroid:
		return s.analyzeAndroid(args)
	case modeImpact:
		return s.analyzeImpact(args)
	default:
		return errorResult("unknown mode: " + mode + "; valid: " + formatList(analyzeModes))
	}
}

// analyzeCode runs rules against a single in-memory buffer.
func (s *Server) analyzeCode(args analyzeArgs) ToolResult {
	if args.Code == "" {
		return errorResult("'code' argument is required for mode=code")
	}
	s.firNoticeFor([]string{args.Path}, args.Config)

	columns, err := s.parseAndAnalyzeColumns(args.Code, args.Path)
	if err != nil {
		return errorResult(err.Error())
	}

	if len(args.Rules) > 0 {
		ruleSet := make(map[string]bool, len(args.Rules))
		for _, r := range args.Rules {
			ruleSet[r] = true
		}
		columns = filterFindingColumns(&columns, func(columns *scanner.FindingColumns, row int) bool {
			return ruleSet[columns.RuleAt(row)]
		})
	}

	if args.Severity != "" {
		minLevel := severityLevel(args.Severity)
		columns = filterFindingColumns(&columns, func(columns *scanner.FindingColumns, row int) bool {
			return severityLevel(columns.SeverityAt(row)) <= minLevel
		})
	}

	return findingsToResultColumns(&columns)
}

// analyzeProject runs rules against multiple paths and returns a summary.
func (s *Server) analyzeProject(args analyzeArgs) ToolResult {
	if len(args.Paths) == 0 {
		return errorResult("'paths' argument is required for mode=project")
	}
	s.firNoticeFor(args.Paths, args.Config)

	format := args.Format
	if format == "" {
		format = "summary"
	}

	ktFiles, err := scanner.CollectKotlinFiles(args.Paths, nil)
	if err != nil {
		return errorResult("collecting files: " + err.Error())
	}

	if len(ktFiles) == 0 {
		return errorResult("no Kotlin files found in the specified paths")
	}

	files, parseErrs := scanner.ScanFiles(context.Background(), ktFiles, 4)
	if len(files) == 0 && len(parseErrs) > 0 {
		return errorResult("scanning files: " + joinErrors(parseErrs))
	}

	type fileResult struct {
		File     string `json:"file"`
		Findings int    `json:"findings"`
	}

	collector := scanner.NewFindingCollector(len(files) * 8)
	var perFile []fileResult

	// Rules read paths relative to the project's marked root, as a CLI scan
	// of the same paths does.
	dispatcher := s.analyzerFor(args.Paths).Dispatcher
	dispatcher.BeginRequest()
	for _, f := range files {
		fileColumns, _ := dispatcher.RunColumnsWithStats(f)
		collector.AppendColumns(&fileColumns)
		if format == "detailed" || fileColumns.Len() > 0 {
			perFile = append(perFile, fileResult{
				File:     f.Path,
				Findings: fileColumns.Len(),
			})
		}
	}
	allColumns := collector.Columns()

	ruleCounts := make(map[string]int)
	for row := 0; row < allColumns.Len(); row++ {
		ruleCounts[allColumns.RuleAt(row)]++
	}

	type ruleCount struct {
		Rule  string `json:"rule"`
		Count int    `json:"count"`
	}
	topRules := make([]ruleCount, 0, len(ruleCounts))
	for rule, count := range ruleCounts {
		topRules = append(topRules, ruleCount{Rule: rule, Count: count})
	}
	sort.SliceStable(topRules, func(i, j int) bool {
		if topRules[i].Count != topRules[j].Count {
			return topRules[i].Count > topRules[j].Count
		}
		return topRules[i].Rule < topRules[j].Rule
	})
	if len(topRules) > 10 {
		topRules = topRules[:10]
	}

	type summaryJSON struct {
		TotalFiles    int          `json:"totalFiles"`
		TotalFindings int          `json:"totalFindings"`
		TopRules      []ruleCount  `json:"topRules"`
		PerFile       []fileResult `json:"perFile,omitempty"`
		ParseErrors   []string     `json:"parseErrors,omitempty"`
	}

	summary := summaryJSON{
		TotalFiles:    len(files),
		TotalFindings: allColumns.Len(),
		TopRules:      topRules,
		ParseErrors:   errorStrings(parseErrs),
	}

	if format == "detailed" {
		summary.PerFile = perFile
	}

	return jsonResult(summary)
}

func collectManifestFindings(dispatcher *rules.Dispatcher, collector *scanner.FindingCollector, manifestPaths []string, sources func() []*scanner.File) {
	preferenceFacts := lazyPreferenceActivityFacts(sources)
	for _, manifestPath := range manifestPaths {
		parsed, err := android.ParseManifest(manifestPath)
		if err != nil {
			continue
		}
		rManifest := pipeline.ConvertManifestForRules(android.ConvertManifest(parsed, manifestPath))
		rManifest.ActivityExtendsPreferenceActivity = preferenceFacts()
		file := &scanner.File{
			Path:     manifestPath,
			Language: scanner.LangXML,
			Metadata: rManifest,
		}
		cols, _ := dispatcher.RunManifest(file, rManifest)
		collector.AppendColumns(&cols)
	}
}

// lazyPreferenceActivityFacts computes the preference-activity facts from the project's sources on first use, so
// the ExportedPreferenceActivity rule sees real superclass chains instead of falling back to the class name.
func lazyPreferenceActivityFacts(sources func() []*scanner.File) func() map[string]bool {
	var once sync.Once
	var facts map[string]bool
	return func() map[string]bool {
		once.Do(func() {
			if files := sources(); len(files) > 0 {
				facts = rules.ComputeActivityPreferenceFacts(files)
			}
		})
		return facts
	}
}

// lazyProjectSources parses the project's Kotlin and Java sources once, on first use: the manifest facts above
// and the resource rules that read the sources (OnClick) share them, and a scan that needs neither parses nothing.
func lazyProjectSources(sourceRoot string) func() []*scanner.File {
	var once sync.Once
	var files []*scanner.File
	return func() []*scanner.File {
		once.Do(func() {
			if sourceRoot == "" {
				return
			}
			// Absolute, as android.DetectProject makes the res dirs: OnClick
			// compares a source file's module with its res directory's, and a
			// relative project path never matched (#1908).
			if abs, err := filepath.Abs(sourceRoot); err == nil {
				sourceRoot = abs
			}
			if paths, err := scanner.CollectKotlinFiles([]string{sourceRoot}, nil); err == nil {
				parsed, _ := scanner.ScanFiles(context.Background(), paths, 4)
				files = append(files, parsed...)
			}
			if paths, err := scanner.CollectJavaFiles([]string{sourceRoot}, nil); err == nil {
				parsed, _ := scanner.ScanJavaFiles(context.Background(), paths, 4)
				files = append(files, parsed...)
			}
		})
		return files
	}
}

// collectResourceFindings runs the resource rules once per module group (android.ResDirGroups), over the merged
// resources of the group's directories, as the CLI does. A debug-only translation or a debug override of a main
// layout is then checked as part of its module rather than as a res directory of its own.
func collectResourceFindings(dispatcher *rules.Dispatcher, collector *scanner.FindingCollector, resDirs []string, sources func() []*scanner.File) {
	for _, group := range android.ResDirGroups(resDirs) {
		// A directory that cannot be scanned is left out, as before, without dropping the rest of its module.
		var partial []*android.ResourceIndex
		for _, dir := range group.Dirs {
			if idx, err := android.ScanResourceDir(dir); err == nil {
				partial = append(partial, idx)
			}
		}
		if len(partial) == 0 {
			continue
		}
		idx := android.MergeResourceIndexes(partial...)
		file := &scanner.File{
			Path:     group.Dir,
			Language: scanner.LangXML,
			Metadata: idx,
		}
		cols, _ := dispatcher.RunResource(file, idx, sources)
		collector.AppendColumns(&cols)
	}
}

func collectGradleFindings(dispatcher *rules.Dispatcher, collector *scanner.FindingCollector, gradlePaths []string) {
	for _, gradlePath := range gradlePaths {
		content, err := os.ReadFile(gradlePath)
		if err != nil {
			continue
		}
		cfg, err := android.ParseBuildGradleContent(string(content))
		if err != nil {
			continue
		}
		file := &scanner.File{
			Path:     gradlePath,
			Language: scanner.LangGradle,
			Content:  content,
			Metadata: cfg,
		}
		cols, _ := dispatcher.RunGradle(file, cfg)
		collector.AppendColumns(&cols)
	}
}

func collectIconFindings(dispatcher *rules.Dispatcher, collector *scanner.FindingCollector, resDirs []string) {
	for _, resDir := range resDirs {
		idx, err := android.ScanIconDirs(resDir)
		if err != nil {
			continue
		}
		file := &scanner.File{
			Path:     resDir,
			Language: scanner.LangXML,
			Metadata: idx,
		}
		cols, _ := dispatcher.RunIcons(file, idx)
		collector.AppendColumns(&cols)
	}
}

// analyzeAndroid runs Android-specific rules against an Android project.
func (s *Server) analyzeAndroid(args analyzeArgs) ToolResult {
	if args.ProjectPath == "" {
		return errorResult("'project_path' argument is required for mode=android")
	}

	scope := args.Scope
	if scope == "" {
		scope = "all"
	}

	info, err := os.Stat(args.ProjectPath)
	if err != nil {
		return errorResult("cannot access project path: " + err.Error())
	}
	if !info.IsDir() {
		return errorResult("project_path must be a directory")
	}

	proj := android.DetectProject([]string{args.ProjectPath})
	if proj.IsEmpty() {
		return errorResult("no Android project files found in " + args.ProjectPath)
	}

	collector := scanner.NewFindingCollector(len(proj.ManifestPaths)*4 + len(proj.ResDirs)*8 + len(proj.GradlePaths)*4)

	libraryFacts := librarymodel.FactsForProfile(librarymodel.ProfileFromProject(proj))
	dispatcher := rules.NewDispatcher(api.Registry, nil)
	pipeline.SetDispatcherProjectRoot(dispatcher, []string{args.ProjectPath})
	dispatcher.SetLibraryFacts(libraryFacts)

	sources := lazyProjectSources(args.ProjectPath)
	if scope == "manifest" || scope == "all" {
		collectManifestFindings(dispatcher, collector, proj.ManifestPaths, sources)
	}
	if scope == "resources" || scope == "all" {
		collectResourceFindings(dispatcher, collector, proj.ResDirs, sources)
	}
	if scope == "gradle" || scope == "all" {
		collectGradleFindings(dispatcher, collector, proj.GradlePaths)
	}
	if scope == "icons" || scope == "all" {
		collectIconFindings(dispatcher, collector, proj.ResDirs)
	}

	type findingCompact struct {
		File     string `json:"file"`
		Line     int    `json:"line"`
		Rule     string `json:"rule"`
		Severity string `json:"severity"`
		Message  string `json:"message"`
	}

	type androidResult struct {
		ProjectPath   string           `json:"projectPath"`
		Scope         string           `json:"scope"`
		ManifestCount int              `json:"manifestCount"`
		ResDirCount   int              `json:"resDirCount"`
		GradleCount   int              `json:"gradleCount"`
		TotalFindings int              `json:"totalFindings"`
		Findings      []findingCompact `json:"findings"`
	}

	allColumns := collector.Columns()
	compact := make([]findingCompact, 0, allColumns.Len())
	for row := 0; row < allColumns.Len(); row++ {
		compact = append(compact, findingCompact{
			File:     allColumns.FileAt(row),
			Line:     allColumns.LineAt(row),
			Rule:     allColumns.RuleAt(row),
			Severity: allColumns.SeverityAt(row),
			Message:  allColumns.MessageAt(row),
		})
	}

	result := androidResult{
		ProjectPath:   args.ProjectPath,
		Scope:         scope,
		ManifestCount: len(proj.ManifestPaths),
		ResDirCount:   len(proj.ResDirs),
		GradleCount:   len(proj.GradlePaths),
		TotalFindings: allColumns.Len(),
		Findings:      compact,
	}

	return jsonResult(result)
}

// analyzeImpact counts findings per rule for either a buffer or a path set.
// Useful for "how loud would enabling rule X be?" before flipping config.
func (s *Server) analyzeImpact(args analyzeArgs) ToolResult {
	var (
		allColumns scanner.FindingColumns
		parseErrs  []error
	)

	switch {
	case args.Code != "":
		cols, err := s.parseAndAnalyzeColumns(args.Code, args.Path)
		if err != nil {
			return errorResult(err.Error())
		}
		allColumns = cols

	case len(args.Paths) > 0:
		ktFiles, err := scanner.CollectKotlinFiles(args.Paths, nil)
		if err != nil {
			return errorResult("collecting files: " + err.Error())
		}
		if len(ktFiles) == 0 {
			return errorResult("no Kotlin files found in the specified paths")
		}
		var files []*scanner.File
		files, parseErrs = scanner.ScanFiles(context.Background(), ktFiles, 4)
		if len(files) == 0 && len(parseErrs) > 0 {
			return errorResult("scanning files: " + joinErrors(parseErrs))
		}
		collector := scanner.NewFindingCollector(len(files) * 8)
		dispatcher := s.analyzerFor(args.Paths).Dispatcher
		dispatcher.BeginRequest()
		for _, f := range files {
			cols, _ := dispatcher.RunColumnsWithStats(f)
			collector.AppendColumns(&cols)
		}
		allColumns = *collector.Columns()

	default:
		return errorResult("mode=impact requires either 'code' or 'paths'")
	}

	// Optional rule filter
	ruleSet := map[string]bool{}
	for _, r := range args.Rules {
		ruleSet[r] = true
	}

	counts := make(map[string]int)
	files := make(map[string]map[string]struct{})
	for row := 0; row < allColumns.Len(); row++ {
		rule := allColumns.RuleAt(row)
		if len(ruleSet) > 0 && !ruleSet[rule] {
			continue
		}
		counts[rule]++
		if files[rule] == nil {
			files[rule] = map[string]struct{}{}
		}
		files[rule][allColumns.FileAt(row)] = struct{}{}
	}

	type impactRow struct {
		Rule          string `json:"rule"`
		Findings      int    `json:"findings"`
		FilesAffected int    `json:"filesAffected"`
		Active        bool   `json:"active"`
	}

	rows := make([]impactRow, 0, len(counts))
	for rule, count := range counts {
		rows = append(rows, impactRow{
			Rule:          rule,
			Findings:      count,
			FilesAffected: len(files[rule]),
			Active:        rules.IsDefaultActive(rule),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Findings != rows[j].Findings {
			return rows[i].Findings > rows[j].Findings
		}
		return rows[i].Rule < rows[j].Rule
	})

	type impactResult struct {
		TotalFindings int         `json:"totalFindings"`
		Rules         []impactRow `json:"rules"`
		ParseErrors   []string    `json:"parseErrors,omitempty"`
	}

	return jsonResult(impactResult{
		TotalFindings: allColumns.Len(),
		Rules:         rows,
		ParseErrors:   errorStrings(parseErrs),
	})
}

// joinErrors renders parse errors as a single bounded-length message for
// inclusion in errorResult, keeping the first few errors and noting any
// overflow so callers see representative failures without runaway text.
func joinErrors(errs []error) string {
	const limit = 3
	if len(errs) == 0 {
		return ""
	}
	parts := make([]string, 0, limit+1)
	for i, e := range errs {
		if i >= limit {
			parts = append(parts, "... and more")
			break
		}
		parts = append(parts, e.Error())
	}
	return strings.Join(parts, "; ")
}

// errorStrings converts a slice of errors to their string forms, returning
// nil for an empty input so the JSON `omitempty` tag elides the field.
func errorStrings(errs []error) []string {
	if len(errs) == 0 {
		return nil
	}
	out := make([]string, len(errs))
	for i, e := range errs {
		out[i] = e.Error()
	}
	return out
}
