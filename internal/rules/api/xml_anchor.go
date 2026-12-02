package api

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

// xmlLineCache holds the lines of XML and Gradle files that have findings
// without a precise column, so repeated findings in one file read it once.
// The process lives across many scans in the daemon, LSP and MCP, so the
// cache is scoped to one scan: ResetXMLLineCache starts a new generation when
// an analysis begins, dropping every entry, and an entry is served only to the
// generation that read it. A scan therefore sees one consistent read of each
// file, memory stays bounded by the files one scan reports on, and nothing
// has to be stat'd per finding (#1852, #1882).
var xmlLineCache sync.Map // path -> *xmlLinesEntry

var xmlLineGeneration atomic.Uint64

type xmlLinesEntry struct {
	generation uint64
	lines      [][]byte
}

// ResetXMLLineCache starts a new scan's view of XML and Gradle file lines. Call
// it when an analysis begins (a dispatcher is built, or a long-lived one
// begins a request), so files edited since the previous scan are read again.
func ResetXMLLineCache() {
	xmlLineGeneration.Add(1)
	xmlLineCache.Clear()
}

// xmlLines returns the lines of path as the current scan first read them, or
// nil when it cannot be read.
func xmlLines(path string) [][]byte {
	generation := xmlLineGeneration.Load()
	if v, ok := xmlLineCache.Load(path); ok {
		if e := v.(*xmlLinesEntry); e.generation == generation {
			return e.lines
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		xmlLineCache.Delete(path)
		return nil
	}
	lines := bytes.Split(data, []byte("\n"))
	// A scan that began after this read started stores under its own
	// generation only, so a late store cannot serve stale lines to it.
	if xmlLineGeneration.Load() == generation {
		xmlLineCache.Store(path, &xmlLinesEntry{generation: generation, lines: lines})
	}
	return lines
}

// xmlSpan returns the byte span of the token at the 1-based line and column of
// a file without a syntax tree, or 0, 0 when the position is outside the file.
func xmlSpan(path string, line, col int) (start, end int) {
	lines := xmlLines(path)
	if line < 1 || line > len(lines) || col < 1 || col > len(lines[line-1]) {
		return 0, 0
	}
	offset := 0
	for _, l := range lines[:line-1] {
		offset += len(l) + 1
	}
	start = offset + col - 1
	lineEnd := offset + len(lines[line-1])
	end = start + tokenEndAt(lines[line-1], col-1) - (col - 1)
	if end > lineEnd {
		end = lineEnd
	}
	return start, end
}

// xmlIndentCol returns the 1-based column of the first non-blank byte on the
// given 1-based line of an XML file, or 0 when it cannot be determined.
func xmlIndentCol(path string, line int) int {
	if line < 1 {
		return 0
	}
	lines := xmlLines(path)
	if lines == nil {
		return 0
	}
	if line > len(lines) {
		return 0
	}
	return indentColOf(lines[line-1])
}

// indentColOf returns the 1-based column of the first non-blank byte of l, or 0
// when l is blank or starts a CRLF line ending.
func indentColOf(l []byte) int {
	for i, b := range l {
		if b != ' ' && b != '\t' {
			if b == '\r' {
				return 0
			}
			return i + 1
		}
	}
	return 0
}

// anchorXMLColumn gives XML and Gradle findings that carry only a line the
// column of the statement start (first non-blank byte) so they do not point
// into indentation.
//
// bufferLines, when non-nil, are the lines of the content the scan analyzes
// (an open editor buffer); the indent is read from them instead of from disk,
// which may hold different text.
func anchorXMLColumn(file string, line, col int, bufferLines []string) int {
	if col > 1 || line < 1 {
		return col
	}
	if !strings.HasSuffix(file, ".xml") && !strings.HasSuffix(file, ".gradle") && !strings.HasSuffix(file, ".gradle.kts") {
		return col
	}
	if bufferLines != nil {
		if line > len(bufferLines) {
			return col
		}
		if c := indentColOf([]byte(bufferLines[line-1])); c > 0 {
			return c
		}
		return col
	}
	if c := xmlIndentCol(file, line); c > 0 {
		return c
	}
	return col
}
