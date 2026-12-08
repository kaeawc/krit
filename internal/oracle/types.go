package oracle

// Data is the top-level JSON structure produced by krit-fir.
type Data struct {
	Version       int               `json:"version"`
	KotlinVersion string            `json:"kotlinVersion"`
	Files         map[string]*File  `json:"files"`        // source file path → declarations
	Dependencies  map[string]*Class `json:"dependencies"` // FQN → class info from JARs
}

// File holds declarations extracted from a single source file.
type File struct {
	Package      string                     `json:"package"`
	Declarations []*Class                   `json:"declarations"`
	Expressions  map[string]*ExpressionType `json:"expressions,omitempty"` // "line:col" → type
	Diagnostics  []*Diagnostic              `json:"diagnostics,omitempty"` // compiler diagnostics
	// TopLevel lists the file's top-level functions and properties. A payload
	// from a krit-fir that predates the field has none.
	TopLevel []*TopLevel `json:"topLevel,omitempty"`
}

// TopLevel is a top-level function or property krit-fir recorded.
type TopLevel struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // "function" or "property"
	// Visibility is "public", "internal", "private" or "protected".
	Visibility string `json:"visibility,omitempty"`
	FQN        string `json:"fqn"`
	// Signature tells overloads and extensions of one FQN apart
	// ("id|typeParams|context|receiver|params"); a call or callable reference
	// to the declaration records the same string. Two files' private
	// declarations, or two modules' internal ones, can share it.
	Signature string `json:"signature"`
	// NameStartByte and NameEndByte are the UTF-8 byte span of the name as
	// written, backticks included.
	NameStartByte int `json:"nameStartByte"`
	NameEndByte   int `json:"nameEndByte"`
}

// Diagnostic holds a compiler diagnostic emitted by the krit-fir oracle.
type Diagnostic struct {
	FactoryName string `json:"factoryName"` // e.g. "UNREACHABLE_CODE", "USELESS_ELVIS"
	Severity    string `json:"severity"`    // "ERROR", "WARNING", "INFO"
	Message     string `json:"message"`
	Line        int    `json:"line"` // 1-based
	Col         int    `json:"col"`  // 1-based
	StartByte   int    `json:"startByte,omitempty"`
	EndByte     int    `json:"endByte,omitempty"`
	// SmartCastDecls lists the other source files declaring the properties
	// a smart cast behind this verdict relies on. The oracle compiles every
	// module as one, so a verdict naming a file of another module would not
	// hold in a per-module build (see SmartCastCrossesModules).
	SmartCastDecls []string `json:"smartCastDecls,omitempty"`
}

// ExpressionType holds a compiler-resolved type for an expression at a source position.
type ExpressionType struct {
	Type               string   `json:"type"` // FQN like "kotlin.String"
	Nullable           bool     `json:"nullable"`
	StartByte          int      `json:"startByte,omitempty"`
	EndByte            int      `json:"endByte,omitempty"`
	CallTarget         string   `json:"callTarget,omitempty"`         // FQN of resolved function or lexical fallback
	CallTargetResolved bool     `json:"callTargetResolved,omitempty"` // true when callTarget came from oracle resolution
	CallTargetSuspend  bool     `json:"callTargetSuspend,omitempty"`  // true when the resolved callable symbol is suspend
	Annotations        []string `json:"annotations,omitempty"`        // FQNs of annotations on the resolved symbol
	// SmartCastDecls lists the other source files declaring the properties a
	// stable smart cast behind Type relies on, like Diagnostic.SmartCastDecls.
	SmartCastDecls []string `json:"smartCastDecls,omitempty"`
	// CallTargetSignature is the TopLevel.Signature of a top-level call
	// target; empty for a member, an unresolved call or an older payload.
	CallTargetSignature string `json:"callTargetSignature,omitempty"`
	// ReferenceTarget is the FQN a callable reference (`::load`) names. It is
	// apart from CallTarget because rules read CallTarget as a call.
	ReferenceTarget          string `json:"referenceTarget,omitempty"`
	ReferenceTargetSignature string `json:"referenceTargetSignature,omitempty"`
}

// Class describes a class, interface, object, or enum.
type Class struct {
	FQN            string    `json:"fqn"`
	Kind           string    `json:"kind"` // class, interface, object, enum, sealed class, sealed interface
	Supertypes     []string  `json:"supertypes"`
	IsSealed       bool      `json:"isSealed"`
	IsData         bool      `json:"isData"`
	IsOpen         bool      `json:"isOpen"`
	IsAbstract     bool      `json:"isAbstract"`
	Visibility     string    `json:"visibility"`
	TypeParameters []string  `json:"typeParameters,omitempty"`
	Members        []*Member `json:"members,omitempty"`
	Annotations    []string  `json:"annotations,omitempty"` // FQNs
	Line           int       `json:"line,omitempty"`        // 1-based source line when known
	Column         int       `json:"column,omitempty"`      // 1-based source column when known
	JARPath        string    `json:"jarPath,omitempty"`     // dependency JAR containing this class, when known
}

// Member describes a function or property within a class.
type Member struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"` // function, property
	ReturnType  string   `json:"returnType"`
	Nullable    bool     `json:"nullable"`
	Visibility  string   `json:"visibility"`
	IsOverride  bool     `json:"isOverride,omitempty"`
	IsAbstract  bool     `json:"isAbstract,omitempty"`
	Params      []*Param `json:"params,omitempty"`
	Annotations []string `json:"annotations,omitempty"` // FQNs
	Line        int      `json:"line,omitempty"`        // 1-based source line when known
	Column      int      `json:"column,omitempty"`      // 1-based source column when known
}

// Param describes a function parameter.
type Param struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
}
