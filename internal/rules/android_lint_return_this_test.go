package rules_test

import "testing"

// An override is matched to the @ReturnThis method it overrides structurally: use-site variance in the override's
// spelling (`List<out CharSequence>` for the super's `List<T>`) and the names of the method's own type parameters do
// not tell the two apart, while a real overload with another type argument stays a different method (#2105).
func TestReturnThisOverrideMatchingIsStructural(t *testing.T) {
	const head = `package p

import androidx.annotation.ReturnThis

`
	cases := []struct {
		name, src string
		want      int
	}{
		{"use-site variance spelled differently", `
open class Reader<T> {
    @ReturnThis
    open fun add(values: List<T>): Reader<T> = this

    @ReturnThis
    open fun addAll(values: Map<String, List<T>>): Reader<T> = this
}

class TextReader : Reader<CharSequence>() {
    override fun add(values: List<out CharSequence>): Reader<CharSequence> = TextReader()

    override fun addAll(values: Map<String, List<out CharSequence>>): Reader<CharSequence> = TextReader()
}
`, 2},
		{"super spells the variance, the override does not", `
open class Reader<T> {
    @ReturnThis
    open fun sortWith(comparator: Comparator<in T>): Reader<T> = this
}

class TextReader : Reader<CharSequence>() {
    override fun sortWith(comparator: Comparator<CharSequence>): Reader<CharSequence> = TextReader()
}
`, 1},
		{"variance in the subclass's supertype argument", `
open class Box<T> {
    @ReturnThis
    open fun add(value: T): Box<T> = this
}

class ListBox : Box<List<out CharSequence>>() {
    override fun add(value: List<out CharSequence>): Box<List<out CharSequence>> = ListBox()
}

class PlainListBox : Box<List<out CharSequence>>() {
    override fun add(value: List<CharSequence>): Box<List<out CharSequence>> = PlainListBox()
}
`, 2},
		{"own type parameters named differently", `
open class Shadow {
    @ReturnThis
    open fun <T, U> put(key: T, value: List<U>): Shadow = this
}

class Impl : Shadow() {
    override fun <A, B> put(key: A, value: List<B>): Shadow = Impl()
}
`, 1},
		{"own type parameters in another order are another method", `
open class Shadow {
    @ReturnThis
    open fun <T, U> put(key: T, value: U): Shadow = this
}

class Impl : Shadow() {
    override fun <A, B> put(key: B, value: A): Shadow = Impl()
}
`, 0},
		{"an overload with another type argument is not the annotated method", `
open class Reader {
    @ReturnThis
    open fun add(values: List<String>): Reader = this

    open fun add(values: List<Int>): Reader = this
}

class Impl : Reader() {
    override fun add(values: List<Int>): Reader = Impl()
}
`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runRuleByName(t, "ReturnThis", head+tc.src); len(got) != tc.want {
				t.Fatalf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}
