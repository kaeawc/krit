// Package snapshottest builds small Play SDK Index snapshots for tests, in
// the wire format of the published index.proto.
package snapshottest

import (
	"bytes"
	"compress/gzip"
)

// Version is one library version and its labels.
type Version struct {
	Version  string
	Latest   bool
	Severity int
	// Critical adds critical_issue_info with this description when non-nil.
	Critical *string
	// Outdated adds outdated_issue_info recommending these lower bounds.
	Outdated []string
	// Policies adds policy_issues_info with these SdkPolicy values.
	Policies []int
	// Vulnerabilities adds security_vulnerabilities_info with these types.
	Vulnerabilities []int
}

// Library is one Maven artifact.
type Library struct {
	Group, Artifact string
	Versions        []Version
	// DeprecatedAt sets library_deprecation's timestamp when non-zero; the
	// published snapshot sends an empty library_deprecation otherwise, and so
	// does this builder.
	DeprecatedAt int64
}

// Sdk groups libraries under one SDK.
type Sdk struct {
	Name, Developer, IndexURL string
	Libraries                 []Library
}

// Encode returns the raw Index protobuf.
func Encode(sdks ...Sdk) []byte {
	var idx []byte
	for _, s := range sdks {
		var sdk []byte
		for _, l := range s.Libraries {
			sdk = appendBytes(sdk, 1, encodeLibrary(l))
		}
		sdk = appendString(sdk, 2, s.IndexURL)
		sdk = appendString(sdk, 3, s.Name)
		sdk = appendString(sdk, 4, s.Developer)
		idx = appendBytes(idx, 1, sdk)
	}
	return idx
}

// EncodeGzip returns the gzip-compressed Index protobuf, as published.
func EncodeGzip(sdks ...Sdk) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(Encode(sdks...))
	_ = zw.Close()
	return buf.Bytes()
}

func encodeLibrary(l Library) []byte {
	var maven []byte
	maven = appendString(maven, 1, l.Group)
	maven = appendString(maven, 2, l.Artifact)
	out := appendBytes(nil, 1, appendBytes(nil, 1, maven))
	for _, v := range l.Versions {
		out = appendBytes(out, 2, encodeVersion(v))
	}
	var dep []byte
	if l.DeprecatedAt != 0 {
		dep = appendVarint(dep, 1, uint64(l.DeprecatedAt))
	}
	return appendBytes(out, 3, dep)
}

func encodeVersion(v Version) []byte {
	var labels []byte
	if v.Critical != nil {
		labels = appendBytes(labels, 1, appendString(nil, 1, *v.Critical))
	}
	if v.Outdated != nil {
		var info []byte
		for _, lb := range v.Outdated {
			info = appendBytes(info, 1, appendString(nil, 1, lb))
		}
		labels = appendBytes(labels, 2, info)
	}
	if v.Policies != nil {
		labels = appendBytes(labels, 3, appendBytes(nil, 1, packed(v.Policies)))
	}
	if v.Severity != 0 {
		labels = appendVarint(labels, 4, uint64(v.Severity))
	}
	if v.Vulnerabilities != nil {
		labels = appendBytes(labels, 5, appendBytes(nil, 1, packed(v.Vulnerabilities)))
	}
	out := appendString(nil, 1, v.Version)
	out = appendBytes(out, 2, labels)
	if v.Latest {
		out = appendVarint(out, 3, 1)
	}
	return out
}

func packed(vals []int) []byte {
	var out []byte
	for _, v := range vals {
		out = varint(out, uint64(v))
	}
	return out
}

func varint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func appendVarint(b []byte, num int, v uint64) []byte {
	return varint(varint(b, uint64(num)<<3), v)
}

func appendBytes(b []byte, num int, v []byte) []byte {
	b = varint(b, uint64(num)<<3|2)
	b = varint(b, uint64(len(v)))
	return append(b, v...)
}

func appendString(b []byte, num int, s string) []byte {
	if s == "" {
		return b
	}
	return appendBytes(b, num, []byte(s))
}
