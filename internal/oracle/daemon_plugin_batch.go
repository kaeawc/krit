package oracle

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Batched custom-rule requests (#2141). openPluginSession uploads the rule
// selection and the project payloads once, analyzePluginFiles checks many
// files against that session, and closePluginSession releases it.
const (
	openPluginSessionMethod  = "openPluginSession"
	analyzePluginFilesMethod = "analyzePluginFiles"
	closePluginSessionMethod = "closePluginSession"
	// unknownPluginSession is the error prefix krit-fir answers with when a
	// batch names a session it does not hold (evicted, or the JVM restarted).
	unknownPluginSession = "Unknown plugin session"
)

// ErrPluginBatchUnsupported means the daemon's krit-fir predates batched
// custom-rule requests; callers fall back to AnalyzePluginFile per file.
var ErrPluginBatchUnsupported = errors.New("krit-fir does not support batched custom rules")

// ErrPluginSessionLost means the daemon no longer holds the custom-rule
// session a batch named; callers open a new session and retry.
var ErrPluginSessionLost = errors.New("krit-fir lost the custom-rule session")

// PluginPayloads holds the project facts a custom-rule session carries. A nil
// field means no selected rule declared its capability, or the project has
// no such facts.
type PluginPayloads struct {
	Gradle    *PluginGradleProfile
	Manifest  *PluginManifestProfile
	Resources *PluginResourcesProfile
	Modules   *PluginModulesProfile
	CrossFile *PluginCrossFileProfile
}

// PluginSessionRequest is what OpenPluginSession uploads once per run.
type PluginSessionRequest struct {
	Jars []string
	// JarDigests is the SHA-256 of each jar the caller keyed its results on, "" to skip one. krit-fir fails the
	// request when a jar's bytes differ; an older krit-fir ignores it.
	JarDigests  []string
	RuleIDs     []string
	RuleConfigs map[string]map[string]interface{}
	Payloads    PluginPayloads
}

// PluginSourceFile is one file of an analyzePluginFiles batch.
type PluginSourceFile struct {
	Path   string
	Source []byte
}

// AnalyzePluginFilesResult is the result of one analyzePluginFiles batch.
// Findings keep the order of the requested files, then the order of the
// rules within a file.
type AnalyzePluginFilesResult struct {
	Findings []PluginFinding `json:"findings"`
	// RuleErrors maps a file to the rules that threw on it and their messages.
	RuleErrors map[string]map[string]string `json:"ruleErrors,omitempty"`
	// FileErrors maps a file that could not be checked at all (unreadable,
	// unparsable) to the reason.
	FileErrors map[string]string `json:"fileErrors,omitempty"`
}

// OpenPluginSession loads the jars and stores the rule selection and project
// payloads in the daemon, returning the session id later batches name. It
// returns ErrPluginBatchUnsupported when krit-fir does not know the request.
func (d *Daemon) OpenPluginSession(req PluginSessionRequest) (string, error) {
	if d.noPluginBatch.Load() {
		return "", ErrPluginBatchUnsupported
	}
	params := map[string]interface{}{
		"jars":    AbsolutePaths(req.Jars),
		"ruleIds": req.RuleIDs,
	}
	if len(req.JarDigests) > 0 {
		params["jarDigests"] = req.JarDigests
	}
	if len(req.RuleConfigs) > 0 {
		params["ruleConfigs"] = req.RuleConfigs
	}
	addPluginPayloadParams(params, req.Payloads)

	d.mu.Lock()
	result, err := d.sendResult(openPluginSessionMethod, params)
	d.mu.Unlock()
	if err != nil {
		if isUnknownMethod(err, openPluginSessionMethod) {
			d.noPluginBatch.Store(true)
			return "", ErrPluginBatchUnsupported
		}
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("%s returned nil result", openPluginSessionMethod)
	}
	var out struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(*result, &out); err != nil {
		return "", fmt.Errorf("unmarshal %s response: %w", openPluginSessionMethod, err)
	}
	if out.SessionID == "" {
		return "", fmt.Errorf("%s returned no session id", openPluginSessionMethod)
	}
	return out.SessionID, nil
}

// AnalyzePluginFiles runs the session's rules on files. threads bounds how
// many files krit-fir checks at once. A rule that throws on a file is reported
// in RuleErrors and the other files still run; ErrPluginSessionLost means the
// session must be reopened.
func (d *Daemon) AnalyzePluginFiles(sessionID string, files []PluginSourceFile, threads int) (AnalyzePluginFilesResult, error) {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	requested, spelling := d.requestSpelling(paths)
	wire := make([]map[string]string, len(files))
	for i, f := range files {
		wire[i] = map[string]string{"path": requested[i], "source": string(f.Source)}
	}
	params := map[string]interface{}{
		"sessionId": sessionID,
		"files":     wire,
	}
	if threads > 0 {
		params["threads"] = threads
	}
	d.addRetargetParams(params)
	result, err := d.sendResult(analyzePluginFilesMethod, params)
	if err != nil {
		if strings.Contains(err.Error(), unknownPluginSession) {
			return AnalyzePluginFilesResult{}, fmt.Errorf("%w: %w", ErrPluginSessionLost, err)
		}
		return AnalyzePluginFilesResult{}, err
	}
	if result == nil {
		return AnalyzePluginFilesResult{}, fmt.Errorf("%s returned nil result", analyzePluginFilesMethod)
	}
	var out AnalyzePluginFilesResult
	if err := json.Unmarshal(*result, &out); err != nil {
		return AnalyzePluginFilesResult{}, fmt.Errorf("unmarshal %s response: %w", analyzePluginFilesMethod, err)
	}
	for i := range out.Findings {
		out.Findings[i].File = spelling.Caller(out.Findings[i].File)
	}
	out.RuleErrors = CallerKeys(spelling, out.RuleErrors)
	out.FileErrors = CallerKeys(spelling, out.FileErrors)
	return out, nil
}

// ClosePluginSession releases a session. Krit-fir also drops the oldest
// sessions on its own, so a failed close leaks nothing for long.
func (d *Daemon) ClosePluginSession(sessionID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.sendResult(closePluginSessionMethod, map[string]interface{}{"sessionId": sessionID})
	return err
}

func addPluginPayloadParams(params map[string]interface{}, p PluginPayloads) {
	if p.Gradle != nil {
		params["gradle"] = p.Gradle
	}
	if p.Manifest != nil {
		params["manifest"] = p.Manifest
	}
	if p.Resources != nil {
		params["resources"] = p.Resources
	}
	if p.Modules != nil {
		params["moduleIndex"] = p.Modules
	}
	if p.CrossFile != nil {
		params["crossFile"] = p.CrossFile
	}
}

// isUnknownMethod reports whether err is krit-fir refusing method.
func isUnknownMethod(err error, method string) bool {
	return err != nil && strings.Contains(err.Error(), "Unknown command: "+method)
}
