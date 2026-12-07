package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const workspaceSymbolFixtureA = `
package demo.alpha

class UserRepository {
    val userCache = 1
    fun loadUser() = Unit
}

interface UserStore

object Registry

fun topLevelHelper() = Unit
`

const workspaceSymbolFixtureB = `
package demo.beta

enum class Color { RED }

class Unrelated
`

func workspaceSymbolServer(t *testing.T) *Server {
	t.Helper()
	root := t.TempDir()
	writeLSPTestFile(t, filepath.Join(root, "A.kt"), workspaceSymbolFixtureA)
	writeLSPTestFile(t, filepath.Join(root, "B.kt"), workspaceSymbolFixtureB)
	idx, err := SourceWorkspaceIndexer{}.BuildWorkspaceIndex(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(nil, newSyncBuffer())
	server.SetOracleIndex(idx)
	return server
}

func querySymbols(t *testing.T, s *Server, query string) []SymbolInformation {
	t.Helper()
	out := newSyncBuffer()
	s.writer = out
	raw, err := json.Marshal(WorkspaceSymbolParams{Query: query})
	if err != nil {
		t.Fatal(err)
	}
	s.handleWorkspaceSymbol(&Request{JSONRPC: "2.0", ID: float64(7), Method: "workspace/symbol", Params: raw})
	msgs, err := collectMessages(out.Bytes())
	if err != nil || len(msgs) == 0 {
		t.Fatalf("no response: %v", err)
	}
	var resp struct {
		Result []SymbolInformation `json:"result"`
	}
	if err := json.Unmarshal(msgs[len(msgs)-1], &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Result == nil {
		t.Fatalf("result must be an array: %s", msgs[len(msgs)-1])
	}
	return resp.Result
}

func findSymbol(syms []SymbolInformation, name string) *SymbolInformation {
	for i := range syms {
		if syms[i].Name == name {
			return &syms[i]
		}
	}
	return nil
}

func TestWorkspaceSymbolCapabilityAdvertised(t *testing.T) {
	out := newSyncBuffer()
	server := NewServer(nil, out)
	server.handleInitialize(initializeRequest(t, "", nil))
	msgs, _ := collectMessages(out.Bytes())
	if len(msgs) == 0 {
		t.Fatal("no initialize response")
	}
	if !strings.Contains(string(msgs[0]), `"workspaceSymbolProvider":true`) {
		t.Fatalf("workspaceSymbolProvider missing: %s", msgs[0])
	}
}

func TestWorkspaceSymbolPrefixRanksBeforeFuzzy(t *testing.T) {
	syms := querySymbols(t, workspaceSymbolServer(t), "user")
	if len(syms) < 3 {
		t.Fatalf("want UserRepository, UserStore, userCache, loadUser; got %+v", syms)
	}
	for _, want := range []string{"userCache", "UserStore", "loadUser"} {
		if findSymbol(syms, want) == nil {
			t.Errorf("missing %s in %+v", want, syms)
		}
	}
	last := -1
	for i, s := range syms {
		if strings.HasPrefix(strings.ToLower(s.Name), "user") {
			if last != i-1 {
				t.Fatalf("prefix matches are not first: %+v", syms)
			}
			last = i
		}
	}
	if syms[len(syms)-1].Name != "loadUser" {
		t.Errorf("fuzzy-only match should rank last: %+v", syms)
	}
}

func TestWorkspaceSymbolFuzzySubsequence(t *testing.T) {
	syms := querySymbols(t, workspaceSymbolServer(t), "tlh")
	if len(syms) != 1 || syms[0].Name != "topLevelHelper" {
		t.Fatalf("want only topLevelHelper, got %+v", syms)
	}
	if got := querySymbols(t, workspaceSymbolServer(t), "zzz"); len(got) != 0 {
		t.Fatalf("want no matches, got %+v", got)
	}
}

func TestWorkspaceSymbolKindsAndContainers(t *testing.T) {
	syms := querySymbols(t, workspaceSymbolServer(t), "")
	cases := []struct {
		name      string
		kind      int
		container string
	}{
		{"UserRepository", SymbolKindClass, "demo.alpha"},
		{"UserStore", SymbolKindInterface, "demo.alpha"},
		{"Registry", SymbolKindClass, "demo.alpha"},
		{"topLevelHelper", SymbolKindFunction, "demo.alpha"},
		{"loadUser", SymbolKindMethod, "demo.alpha.UserRepository"},
		{"userCache", SymbolKindProperty, "demo.alpha.UserRepository"},
		{"Unrelated", SymbolKindClass, "demo.beta"},
	}
	for _, c := range cases {
		got := findSymbol(syms, c.name)
		if got == nil {
			t.Errorf("missing %s", c.name)
			continue
		}
		if got.Kind != c.kind || got.ContainerName != c.container {
			t.Errorf("%s: kind=%d container=%q, want kind=%d container=%q", c.name, got.Kind, got.ContainerName, c.kind, c.container)
		}
		if !strings.HasSuffix(got.Location.URI, ".kt") {
			t.Errorf("%s: bad URI %q", c.name, got.Location.URI)
		}
	}
	if got := findSymbol(syms, "Color"); got == nil || got.ContainerName != "demo.beta" {
		t.Errorf("Color enum missing or wrong container: %+v", got)
	}
}

func TestWorkspaceSymbolEmptyQueryIsSortedAndCapped(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	b.WriteString("package big\n")
	for i := 0; i < maxWorkspaceSymbolResults+50; i++ {
		fmt.Fprintf(&b, "class C%04d\n", i)
	}
	writeLSPTestFile(t, filepath.Join(root, "Big.kt"), b.String())
	idx, err := SourceWorkspaceIndexer{}.BuildWorkspaceIndex(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(nil, newSyncBuffer())
	server.SetOracleIndex(idx)
	syms := querySymbols(t, server, "")
	if len(syms) != maxWorkspaceSymbolResults {
		t.Fatalf("want %d results, got %d", maxWorkspaceSymbolResults, len(syms))
	}
	if syms[0].Name != "C0000" || syms[1].Name != "C0001" {
		t.Errorf("empty query not sorted by name: %s, %s", syms[0].Name, syms[1].Name)
	}
}

func TestWorkspaceSymbolWithoutIndexReturnsEmpty(t *testing.T) {
	server := NewServer(nil, newSyncBuffer())
	start := time.Now()
	if got := querySymbols(t, server, "x"); len(got) != 0 {
		t.Fatalf("want empty, got %+v", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("request blocked too long")
	}
}
