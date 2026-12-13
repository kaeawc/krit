// Package playsdkindex reads the Google Play SDK Index snapshot: the list of
// Maven library versions Google Play flags as outdated, vulnerable,
// non-compliant with Play policy, deprecated, or carrying a critical issue
// reported by the SDK's author.
//
// Android Lint's PlaySdkIndexNonCompliant, PlaySdkIndexVulnerability,
// PlaySdkIndexDeprecated, PlaySdkIndexGenericIssues, OutdatedLibrary and
// RiskyLibrary checks read the same snapshot (#1121). Krit never downloads it
// during a scan: the snapshot is fetched only when the user opts in (`krit
// play-sdk-index fetch`), cached under the user state directory with an
// expiry, and can be read hermetically from a vendored copy.
package playsdkindex

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"sort"
)

// maxSnapshotBytes caps the decompressed snapshot. The published snapshot is
// well under 1 MiB; the cap only stops a hostile or corrupt download from
// exhausting memory.
const maxSnapshotBytes = 64 << 20

// Severity is LibraryVersionLabels.Severity from the snapshot's index.proto.
type Severity int

const (
	SeverityUnknown     Severity = 0
	SeverityBlocking    Severity = 1
	SeverityNonBlocking Severity = 2
	SeverityNone        Severity = 3
)

func (s Severity) String() string {
	switch s {
	case SeverityBlocking:
		return "blocking"
	case SeverityNonBlocking:
		return "non-blocking"
	case SeverityNone:
		return "none"
	default:
		return "unknown"
	}
}

// MarshalText writes the severity's name in JSON.
func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText reads a name MarshalText wrote; any other is SeverityUnknown.
func (s *Severity) UnmarshalText(b []byte) error {
	*s = SeverityUnknown
	for _, v := range []Severity{SeverityBlocking, SeverityNonBlocking, SeverityNone} {
		if v.String() == string(b) {
			*s = v
		}
	}
	return nil
}

// VersionRange is a recommended replacement range. Either bound may be empty.
type VersionRange struct {
	LowerBound string `json:"lowerBound,omitempty"`
	UpperBound string `json:"upperBound,omitempty"`
}

// Labels are the flags the index attaches to one library version.
type Labels struct {
	Severity Severity `json:"severity,omitempty"`
	// Critical is set when the SDK's author reported a critical issue with
	// this version; CriticalDescription carries their note, possibly empty.
	Critical            bool   `json:"critical,omitempty"`
	CriticalDescription string `json:"criticalDescription,omitempty"`
	// Outdated is set when the author marked the version outdated.
	Outdated            bool           `json:"outdated,omitempty"`
	OutdatedRecommended []VersionRange `json:"outdatedRecommended,omitempty"`
	// PolicyViolations lists the Play policies the version violates, as the
	// index's SdkPolicy names (for example "SDK_POLICY_USER_DATA").
	PolicyViolations  []string       `json:"policyViolations,omitempty"`
	PolicyIssue       bool           `json:"policyIssue,omitempty"`
	PolicyRecommended []VersionRange `json:"policyRecommended,omitempty"`
	// Vulnerabilities lists the security vulnerability types, as the
	// index's SdkSecurityVulnerabilityType names.
	Vulnerabilities []string `json:"vulnerabilities,omitempty"`
	SecurityIssue   bool     `json:"securityIssue,omitempty"`
}

// Empty reports whether the version carries no flag at all.
func (l Labels) Empty() bool {
	return !l.Critical && !l.Outdated && !l.PolicyIssue && !l.SecurityIssue
}

// Version is one indexed version of a library.
type Version struct {
	Version string `json:"version"`
	Latest  bool   `json:"latest,omitempty"`
	Labels  Labels `json:"labels"`
}

// Alternative is a library the index suggests in place of a deprecated one.
type Alternative struct {
	SdkName  string `json:"sdkName,omitempty"`
	Group    string `json:"group,omitempty"`
	Artifact string `json:"artifact,omitempty"`
}

// Deprecation marks a whole library as deprecated by its author.
type Deprecation struct {
	TimestampSeconds int64         `json:"timestampSeconds,omitempty"`
	Alternatives     []Alternative `json:"alternatives,omitempty"`
}

// Library is one Maven artifact in the index.
type Library struct {
	Group       string              `json:"group"`
	Artifact    string              `json:"artifact"`
	SdkName     string              `json:"sdkName,omitempty"`
	Developer   string              `json:"developer,omitempty"`
	IndexURL    string              `json:"indexUrl,omitempty"`
	GoogleOwned bool                `json:"googleOwned,omitempty"`
	Deprecation *Deprecation        `json:"deprecation,omitempty"`
	Versions    map[string]*Version `json:"versions,omitempty"`
}

// Index is a decoded snapshot, keyed by "group:artifact".
type Index struct {
	libraries map[string]*Library
}

// Len returns the number of indexed libraries.
func (x *Index) Len() int {
	if x == nil {
		return 0
	}
	return len(x.libraries)
}

// Library returns the indexed library for group:artifact.
func (x *Index) Library(group, artifact string) (*Library, bool) {
	if x == nil {
		return nil, false
	}
	lib, ok := x.libraries[group+":"+artifact]
	return lib, ok
}

// Libraries returns the indexed libraries sorted by coordinate.
func (x *Index) Libraries() []*Library {
	if x == nil {
		return nil
	}
	out := make([]*Library, 0, len(x.libraries))
	for _, lib := range x.libraries {
		out = append(out, lib)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Artifact < out[j].Artifact
	})
	return out
}

// Decode reads a snapshot: the gzip-compressed Index protobuf the index
// publishes, or the uncompressed protobuf.
func Decode(data []byte) (*Index, error) {
	raw := data
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("play sdk index: gunzip: %w", err)
		}
		raw, err = io.ReadAll(io.LimitReader(zr, maxSnapshotBytes+1))
		if err != nil {
			return nil, fmt.Errorf("play sdk index: gunzip: %w", err)
		}
		if len(raw) > maxSnapshotBytes {
			return nil, fmt.Errorf("play sdk index: snapshot exceeds %d bytes", maxSnapshotBytes)
		}
	}
	idx := &Index{libraries: make(map[string]*Library)}
	err := eachField(raw, func(num int, wt wireType, _ uint64, b []byte) error {
		if num == 1 && wt == wireBytes { // Index.sdks
			return decodeSdk(b, idx)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("play sdk index: %w", err)
	}
	if len(idx.libraries) == 0 {
		return nil, errors.New("play sdk index: snapshot lists no libraries")
	}
	return idx, nil
}

type sdkInfo struct {
	name, developer, indexURL string
	googleOwned               bool
}

func decodeSdk(b []byte, idx *Index) error {
	var info sdkInfo
	var libs [][]byte
	err := eachField(b, func(num int, wt wireType, v uint64, sub []byte) error {
		switch {
		case num == 1 && wt == wireBytes:
			libs = append(libs, sub)
		case num == 2 && wt == wireBytes:
			info.indexURL = string(sub)
		case num == 3 && wt == wireBytes:
			info.name = string(sub)
		case num == 4 && wt == wireBytes:
			info.developer = string(sub)
		case num == 9 && wt == wireVarint:
			info.googleOwned = v != 0
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, lb := range libs {
		lib, err := decodeLibrary(lb)
		if err != nil {
			return err
		}
		if lib.Group == "" || lib.Artifact == "" {
			continue
		}
		lib.SdkName, lib.Developer, lib.IndexURL, lib.GoogleOwned = info.name, info.developer, info.indexURL, info.googleOwned
		key := lib.Group + ":" + lib.Artifact
		if prev, ok := idx.libraries[key]; ok {
			for v, ver := range lib.Versions {
				prev.Versions[v] = ver
			}
			if prev.Deprecation == nil {
				prev.Deprecation = lib.Deprecation
			}
			continue
		}
		idx.libraries[key] = lib
	}
	return nil
}

func decodeLibrary(b []byte) (*Library, error) {
	lib := &Library{Versions: make(map[string]*Version)}
	err := eachField(b, func(num int, wt wireType, _ uint64, sub []byte) error {
		if wt != wireBytes {
			return nil
		}
		switch num {
		case 1: // library_id
			return eachField(sub, func(n int, w wireType, _ uint64, maven []byte) error {
				if n == 1 && w == wireBytes {
					var err error
					lib.Group, lib.Artifact, err = decodeMaven(maven)
					return err
				}
				return nil
			})
		case 2: // versions
			ver, err := decodeVersion(sub)
			if err != nil {
				return err
			}
			if ver.Version != "" {
				lib.Versions[ver.Version] = ver
			}
		case 3: // library_deprecation
			dep, err := decodeDeprecation(sub)
			if err != nil {
				return err
			}
			// The published snapshot carries an empty library_deprecation
			// on every library; only a timestamp or an alternative marks
			// the library deprecated.
			if dep.TimestampSeconds > 0 || len(dep.Alternatives) > 0 {
				lib.Deprecation = dep
			}
		}
		return nil
	})
	return lib, err
}

func decodeMaven(b []byte) (group, artifact string, err error) {
	err = eachField(b, func(num int, wt wireType, _ uint64, sub []byte) error {
		if wt != wireBytes {
			return nil
		}
		switch num {
		case 1:
			group = string(sub)
		case 2:
			artifact = string(sub)
		}
		return nil
	})
	return group, artifact, err
}

func decodeVersion(b []byte) (*Version, error) {
	ver := &Version{}
	err := eachField(b, func(num int, wt wireType, v uint64, sub []byte) error {
		switch {
		case num == 1 && wt == wireBytes:
			ver.Version = string(sub)
		case num == 2 && wt == wireBytes:
			labels, err := decodeLabels(sub)
			if err != nil {
				return err
			}
			ver.Labels = labels
		case num == 3 && wt == wireVarint:
			ver.Latest = v != 0
		}
		return nil
	})
	return ver, err
}

func decodeLabels(b []byte) (Labels, error) {
	var l Labels
	err := eachField(b, func(num int, wt wireType, v uint64, sub []byte) error {
		switch {
		case num == 1 && wt == wireBytes: // critical_issue_info
			l.Critical = true
			return decodeCritical(sub, &l)
		case num == 2 && wt == wireBytes: // outdated_issue_info
			l.Outdated = true
			return decodeOutdated(sub, &l)
		case num == 3 && wt == wireBytes: // policy_issues_info
			l.PolicyIssue = true
			return decodePolicy(sub, &l)
		case num == 4 && wt == wireVarint:
			l.Severity = Severity(v)
		case num == 5 && wt == wireBytes: // security_vulnerabilities_info
			l.SecurityIssue = true
			return decodeSecurity(sub, &l)
		}
		return nil
	})
	return l, err
}

func decodeCritical(b []byte, l *Labels) error {
	return eachField(b, func(n int, w wireType, _ uint64, s []byte) error {
		if n == 1 && w == wireBytes {
			l.CriticalDescription = string(s)
		}
		return nil
	})
}

func decodeOutdated(b []byte, l *Labels) error {
	return eachField(b, func(n int, w wireType, _ uint64, s []byte) error {
		if n != 1 || w != wireBytes {
			return nil
		}
		r, err := decodeRange(s)
		if err != nil {
			return err
		}
		l.OutdatedRecommended = append(l.OutdatedRecommended, r)
		return nil
	})
}

func decodePolicy(b []byte, l *Labels) error {
	return eachField(b, func(n int, w wireType, ev uint64, s []byte) error {
		switch {
		case n == 1:
			enums, err := enumValues(w, ev, s)
			if err != nil {
				return err
			}
			for _, e := range enums {
				l.PolicyViolations = append(l.PolicyViolations, enumName(sdkPolicyNames, "SDK_POLICY", e))
			}
		case n == 2 && w == wireBytes:
			r, err := decodeRange(s)
			if err != nil {
				return err
			}
			l.PolicyRecommended = append(l.PolicyRecommended, r)
		}
		return nil
	})
}

func decodeSecurity(b []byte, l *Labels) error {
	return eachField(b, func(n int, w wireType, ev uint64, s []byte) error {
		if n != 1 {
			return nil
		}
		enums, err := enumValues(w, ev, s)
		if err != nil {
			return err
		}
		for _, e := range enums {
			l.Vulnerabilities = append(l.Vulnerabilities, enumName(vulnerabilityNames, "SDK_SECURITY_VULNERABILITY_TYPE", e))
		}
		return nil
	})
}

func decodeRange(b []byte) (VersionRange, error) {
	var r VersionRange
	err := eachField(b, func(num int, wt wireType, _ uint64, sub []byte) error {
		if wt != wireBytes {
			return nil
		}
		switch num {
		case 1:
			r.LowerBound = string(sub)
		case 2:
			r.UpperBound = string(sub)
		}
		return nil
	})
	return r, err
}

func decodeDeprecation(b []byte) (*Deprecation, error) {
	dep := &Deprecation{}
	err := eachField(b, func(num int, wt wireType, v uint64, sub []byte) error {
		switch {
		case num == 1 && wt == wireVarint:
			dep.TimestampSeconds = int64(v)
		case num == 2 && wt == wireBytes:
			var alt Alternative
			err := eachField(sub, func(n int, w wireType, _ uint64, s []byte) error {
				if w != wireBytes {
					return nil
				}
				switch n {
				case 1:
					alt.SdkName = string(s)
				case 3:
					var err error
					alt.Group, alt.Artifact, err = decodeMaven(s)
					return err
				}
				return nil
			})
			if err != nil {
				return err
			}
			dep.Alternatives = append(dep.Alternatives, alt)
		}
		return nil
	})
	return dep, err
}

var sdkPolicyNames = map[uint64]string{
	0: "SDK_POLICY_UNKNOWN",
	1: "SDK_POLICY_ADS",
	2: "SDK_POLICY_DEVICE_AND_NETWORK_ABUSE",
	3: "SDK_POLICY_DECEPTIVE_BEHAVIOR",
	4: "SDK_POLICY_USER_DATA",
	5: "SDK_POLICY_PERMISSIONS",
	6: "SDK_POLICY_MOBILE_UNWANTED_SOFTWARE",
	7: "SDK_POLICY_MALWARE",
}

var vulnerabilityNames = map[uint64]string{
	0:  "SDK_SECURITY_VULNERABILITY_TYPE_UNSPECIFIED",
	1:  "SDK_SECURITY_VULNERABILITY_TYPE_UNSAFE_TRUST_MANAGER",
	2:  "SDK_SECURITY_VULNERABILITY_TYPE_UNSAFE_HOSTNAME_VERIFIER",
	3:  "SDK_SECURITY_VULNERABILITY_TYPE_UNSAFE_SSL_ERROR_HANDLER",
	4:  "SDK_SECURITY_VULNERABILITY_TYPE_ZIP_PATH_TRAVERSAL",
	5:  "SDK_SECURITY_VULNERABILITY_TYPE_UNSAFE_WEBVIEW_OAUTH",
	6:  "SDK_SECURITY_VULNERABILITY_TYPE_UNSAFE_CIPHER_MODE",
	7:  "SDK_SECURITY_VULNERABILITY_TYPE_UNSAFE_ENCRYPTION",
	8:  "SDK_SECURITY_VULNERABILITY_TYPE_IMPLICIT_PENDING_INTENT",
	9:  "SDK_SECURITY_VULNERABILITY_TYPE_IMPLICIT_INTERNAL_INTENT",
	10: "SDK_SECURITY_VULNERABILITY_TYPE_CROSS_APP_SCRIPTING",
	11: "SDK_SECURITY_VULNERABILITY_TYPE_FILE_BASED_XSS",
	12: "SDK_SECURITY_VULNERABILITY_TYPE_INTENT_SCHEME_HIJACKING",
	13: "SDK_SECURITY_VULNERABILITY_TYPE_JS_INTERFACE_INJECTION",
	14: "SDK_SECURITY_VULNERABILITY_TYPE_INTENT_REDIRECTION",
	15: "SDK_SECURITY_VULNERABILITY_TYPE_FRAGMENT_INJECTION",
	16: "SDK_SECURITY_VULNERABILITY_TYPE_PATH_TRAVERSAL",
	17: "SDK_SECURITY_VULNERABILITY_TYPE_SQL_INJECTION",
	18: "SDK_SECURITY_VULNERABILITY_TYPE_LEAKED_GCP_KEYS",
	19: "SDK_SECURITY_VULNERABILITY_TYPE_VULNERABLE_LIBS",
}

func enumName(names map[uint64]string, prefix string, v uint64) string {
	if n, ok := names[v]; ok {
		return n
	}
	return fmt.Sprintf("%s_%d", prefix, v)
}

// enumValues reads a repeated enum field in either encoding: one varint per
// field occurrence, or a packed run of varints (proto3's default).
func enumValues(wt wireType, v uint64, b []byte) ([]uint64, error) {
	switch wt {
	case wireVarint:
		return []uint64{v}, nil
	case wireBytes:
		var out []uint64
		for len(b) > 0 {
			x, n := readVarint(b)
			if n <= 0 {
				return nil, errors.New("truncated packed varint")
			}
			out = append(out, x)
			b = b[n:]
		}
		return out, nil
	}
	return nil, nil
}

type wireType int

const (
	wireVarint  wireType = 0
	wireFixed64 wireType = 1
	wireBytes   wireType = 2
	wireFixed32 wireType = 5
)

// eachField walks the fields of one protobuf message, handing each to fn:
// varints as v, length-delimited fields as b. Fixed-width fields are skipped,
// and groups (wire types 3 and 4, absent from proto3) are rejected.
func eachField(buf []byte, fn func(num int, wt wireType, v uint64, b []byte) error) error {
	for len(buf) > 0 {
		key, n := readVarint(buf)
		if n <= 0 {
			return errors.New("truncated field key")
		}
		buf = buf[n:]
		num, wt := int(key>>3), wireType(key&7)
		if num <= 0 {
			return fmt.Errorf("invalid field number %d", num)
		}
		switch wt {
		case wireVarint:
			v, n := readVarint(buf)
			if n <= 0 {
				return errors.New("truncated varint")
			}
			buf = buf[n:]
			if err := fn(num, wt, v, nil); err != nil {
				return err
			}
		case wireBytes:
			l, n := readVarint(buf)
			if n <= 0 || l > uint64(len(buf)-n) {
				return errors.New("truncated length-delimited field")
			}
			b := buf[n : n+int(l)]
			buf = buf[n+int(l):]
			if err := fn(num, wt, 0, b); err != nil {
				return err
			}
		case wireFixed64:
			if len(buf) < 8 {
				return errors.New("truncated fixed64")
			}
			buf = buf[8:]
		case wireFixed32:
			if len(buf) < 4 {
				return errors.New("truncated fixed32")
			}
			buf = buf[4:]
		default:
			return fmt.Errorf("unsupported wire type %d", wt)
		}
	}
	return nil
}

// readVarint decodes a base-128 varint; n is 0 when buf ends first and -1 on
// overflow.
func readVarint(buf []byte) (uint64, int) {
	var x uint64
	for i := 0; i < len(buf) && i < 10; i++ {
		b := buf[i]
		if i == 9 && b > 1 {
			return 0, -1
		}
		x |= uint64(b&0x7f) << (7 * uint(i))
		if b < 0x80 {
			return x, i + 1
		}
	}
	if len(buf) >= 10 {
		return 0, -1
	}
	return 0, 0
}
