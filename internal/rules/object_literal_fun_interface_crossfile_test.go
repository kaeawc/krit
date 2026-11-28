package rules

import "testing"

// An object literal of a `fun interface` declared in another file is
// SAM-convertible; one of a plain Kotlin interface with one abstract
// function is not. The resolver path treated every Kotlin-source interface
// as non-SAM, so the first was never reported (#2033).
func TestObjectLiteralToLambdaFunInterfaceInAnotherFile(t *testing.T) {
	use := "package app\n\nval c = object : Callback {\n    override fun call(x: Int) {\n        println(x)\n    }\n}\n"
	for _, tc := range []struct {
		name, api string
		want      int
	}{
		{"fun interface", "package app\n\nfun interface Callback {\n    fun call(x: Int)\n}\n", 1},
		{"annotated fun interface", "package app\n\n@Deprecated(\"x\")\npublic fun interface Callback {\n    fun call(x: Int)\n}\n", 1},
		{"plain interface", "package app\n\ninterface Callback {\n    fun call(x: Int)\n}\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sources := map[string]string{"Api.kt": tc.api, "Use.kt": use}
			if n := runAbstractRuleAcrossFiles(t, "ObjectLiteralToLambda", "Use.kt", sources); n != tc.want {
				t.Fatalf("got %d finding(s), want %d", n, tc.want)
			}
		})
	}
}
