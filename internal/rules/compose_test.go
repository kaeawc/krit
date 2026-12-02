package rules_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

func TestComposeSideEffectInComposition_FixtureVerdicts(t *testing.T) {
	for _, fixture := range []struct {
		kind  string
		count int
	}{{"positive", 1}, {"negative", 0}} {
		t.Run(fixture.kind, func(t *testing.T) {
			path := filepath.Join(fixtureRoot(t), fixture.kind, "compose", "ComposeSideEffectInComposition.kt")
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			findings := runRuleByName(t, "ComposeSideEffectInComposition", string(source))
			if len(findings) != fixture.count {
				t.Fatalf("fixture findings = %v, want %d", findings, fixture.count)
			}
		})
	}
}

// runRuleWithKotlin runs a rule with project facts that declare the given Kotlin
// language version; an empty version leaves the Kotlin version unknown.
func runRuleWithKotlin(t *testing.T, ruleName, version, code string) []scanner.Finding {
	t.Helper()
	var profile librarymodel.ProjectProfile
	if version != "" {
		profile.Kotlin.LanguageVersion = librarymodel.KnownVersion(version)
	}
	file := parseInline(t, code)
	for _, r := range api.Registry {
		if r.ID == ruleName {
			d := rules.NewDispatcher([]*api.Rule{r}, nil)
			d.SetLibraryFacts(librarymodel.FactsForProfile(profile))
			cols := d.Run(file)
			return cols.Findings()
		}
	}
	t.Fatalf("rule %q not found in registry", ruleName)
	return nil
}

func TestComposeColumnRowInScrollable_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeColumnRowInScrollable", `
package test
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Example(items: List<String>) {
    Column(Modifier.verticalScroll(rememberScrollState())) {
        Header()
        LazyColumn {
            items(items) { item -> RowItem(item) }
        }
    }

    Row(Modifier.horizontalScroll(rememberScrollState())) {
        Sidebar()
        LazyRow {
            items(items) { item -> Chip(item) }
        }
    }
}
`)
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeColumnRowInScrollable_Negative(t *testing.T) {
	findings := runRuleByName(t, "ComposeColumnRowInScrollable", `
package test
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Example(items: List<String>) {
    LazyColumn {
        item { Header() }
        items(items) { item -> RowItem(item) }
    }

    Row(Modifier.horizontalScroll(rememberScrollState())) {
        items.forEach { item -> Chip(item) }
    }

    LazyRow {
        items(items) { item -> Chip(item) }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeDerivedStateMisuse_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeDerivedStateMisuse", `
package test
import androidx.compose.runtime.*

@Composable
fun Example() {
    val enabled by remember { mutableStateOf(true) }
    val isEnabled by remember { derivedStateOf { enabled == true } }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeDerivedStateMisuse_Negative(t *testing.T) {
	findings := runRuleByName(t, "ComposeDerivedStateMisuse", `
package test
import androidx.compose.runtime.*

@Composable
fun Example() {
    val count by remember { mutableStateOf(0) }
    val bucket by remember { derivedStateOf { count / 10 } }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeDerivedStateMisuse_NegativeNumericStateReducedToBoolean(t *testing.T) {
	findings := runRuleByName(t, "ComposeDerivedStateMisuse", `
package test
import androidx.compose.runtime.*

@Composable
fun Example() {
    val count by remember { mutableStateOf(0) }
    val showButton by remember { derivedStateOf { count > 5 } }
}

@Composable
fun Scrolled(scrollOffset: State<Float>) {
    val atTop by remember { derivedStateOf { scrollOffset.value == 0f } }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeDerivedStateMisuse_NegativeComparisonsReduceValue(t *testing.T) {
	findings := runRuleByName(t, "ComposeDerivedStateMisuse", `
package test
import androidx.compose.runtime.*

enum class Phase { LOADING, SUCCESS }

@Composable
fun Example(progress: State<Float>, limit: Int, itemState: State<Phase>, selected: String) {
    val active by remember { mutableStateOf("a") }
    val moving by remember { derivedStateOf { progress.value != 0f } }
    val over by remember { derivedStateOf { progress.value > limit } }
    val done by remember { derivedStateOf { itemState.value == Phase.SUCCESS } }
    val differs by remember { derivedStateOf { active != selected } }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeDerivedStateMisuse_PositiveNumericStateKeyedRemember(t *testing.T) {
	findings := runRuleByName(t, "ComposeDerivedStateMisuse", `
package test
import androidx.compose.runtime.*

@Composable
fun Example() {
    val count by remember { mutableStateOf(0) }
    val isPositive = remember(count) { derivedStateOf { count > 0 } }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeDerivedStateMisuse_PositiveNonNumericState(t *testing.T) {
	findings := runRuleByName(t, "ComposeDerivedStateMisuse", `
package test
import androidx.compose.runtime.*

@Composable
fun Example() {
    val selected by remember { mutableStateOf("none") }
    val hasSelection = remember(selected) { derivedStateOf { selected == "all" } }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeLambdaCapturesUnstableState_Positive(t *testing.T) {
	findings := runRuleWithKotlin(t, "ComposeLambdaCapturesUnstableState", "1.9", `
package test
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable

@Composable
fun Example(vm: Vm, users: List<User>) {
    LazyColumn {
        items(users) { user ->
            Button(onClick = { vm.select(user) }) { Text(user.name) }
        }
    }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

const composeLazyItemClickSource = `
package test
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable

@Composable
fun Example(vm: Vm, users: List<User>) {
    LazyColumn {
        items(users) { user ->
            Button(onClick = { vm.select(user) }) { Text(user.name) }
        }
    }
}
`

func TestComposeLambdaCapturesUnstableState_MessageNamesCapturedItem(t *testing.T) {
	findings := runRuleWithKotlin(t, "ComposeLambdaCapturesUnstableState", "1.9", composeLazyItemClickSource)
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "user") {
		t.Fatalf("expected 1 finding naming the captured item, got %v", findings)
	}
}

func TestComposeLambdaCapturesUnstableState_Negative_StrongSkipping(t *testing.T) {
	for _, version := range []string{"2.0", "2.2", ""} {
		if findings := runRuleWithKotlin(t, "ComposeLambdaCapturesUnstableState", version, composeLazyItemClickSource); len(findings) != 0 {
			t.Fatalf("Kotlin %q: expected no findings with strong skipping, got %v", version, findings)
		}
	}
}

func TestComposeLambdaCapturesUnstableState_Negative_ShadowedLambdaParameter(t *testing.T) {
	findings := runRuleWithKotlin(t, "ComposeLambdaCapturesUnstableState", "1.9", `
package test
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.runtime.Composable

@Composable
fun Example(users: List<User>) {
    LazyColumn {
        items(users) { user ->
            Button(onClick = { user -> println(user) }) { }
        }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for a shadowing parameter, got %v", findings)
	}
}

func TestComposeLambdaCapturesUnstableState_Negative(t *testing.T) {
	findings := runRuleByName(t, "ComposeLambdaCapturesUnstableState", `
package test
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Example(vm: Vm, users: List<User>) {
    LazyColumn {
        items(users) { user ->
            val onClick = remember(user) { { vm.select(user) } }
            Button(onClick = onClick) { Text(user.name) }
        }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeLambdaCapturesUnstableState_NegativePropertyRead(t *testing.T) {
	findings := runRuleByName(t, "ComposeLambdaCapturesUnstableState", `
package test
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable

@Composable
fun Example(vm: Vm, users: List<User>) {
    LazyColumn {
        items(users) { user ->
            Button(onClick = { vm.select(user.id) }) { Text(user.name) }
        }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierFillAfterSize_Positive_FillMaxWidthAfterSize(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierFillAfterSize", `
package test
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.size(48.dp).fillMaxWidth())
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierFillAfterSize_Positive_FillMaxHeightAfterSize(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierFillAfterSize", `
package test
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.size(48.dp).fillMaxHeight())
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierFillAfterSize_Positive_FillMaxSizeAfterSize(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierFillAfterSize", `
package test
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.size(48.dp).fillMaxSize())
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierFillAfterSize_Negative_FillBeforeHeight(t *testing.T) {
	// fillMaxWidth() followed by height() is fine — no size() call in the chain.
	findings := runRuleByName(t, "ComposeModifierFillAfterSize", `
package test
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.fillMaxWidth().height(48.dp))
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierFillAfterSize_Negative_SizeAfterFill(t *testing.T) {
	// size() AFTER fillMax* is not the target pattern (the fillMax is earlier;
	// the explicit size is what actually applies).
	findings := runRuleByName(t, "ComposeModifierFillAfterSize", `
package test
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.fillMaxWidth().size(48.dp))
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierFillAfterSize_Negative_SizeAloneNoFill(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierFillAfterSize", `
package test
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.size(48.dp))
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierFillAfterSize_Negative_UnrelatedChain(t *testing.T) {
	// padding and clickable are unrelated to the size/fillMax interaction.
	findings := runRuleByName(t, "ComposeModifierFillAfterSize", `
package test
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.padding(16.dp).clickable { })
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierBackgroundAfterClip_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierBackgroundAfterClip", `
package test
import androidx.compose.foundation.background
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.background(Color.Red).clip(RoundedCornerShape(8.dp)))
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierBackgroundAfterClip_Negative_CorrectOrder(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierBackgroundAfterClip", `
package test
import androidx.compose.foundation.background
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.clip(RoundedCornerShape(8.dp)).background(Color.Red))
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierBackgroundAfterClip_Negative_BackgroundOnly(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierBackgroundAfterClip", `
package test
import androidx.compose.foundation.background
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color

@Composable
fun Example() {
    Box(Modifier.background(Color.Red))
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierClickableBeforePadding_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierClickableBeforePadding", `
package test
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.padding(16.dp).clickable { })
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierClickableBeforePadding_Negative_ClickableFirst(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierClickableBeforePadding", `
package test
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.clickable { }.padding(16.dp))
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierClickableBeforePadding_Negative_PaddingAlone(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierClickableBeforePadding", `
package test
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@Composable
fun Example() {
    Box(Modifier.padding(16.dp))
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewAnnotationMissing_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposePreviewAnnotationMissing", `
package test
import androidx.compose.runtime.Composable

@Composable
fun FooPreview() { Foo() }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewAnnotationMissing_Negative_HasPreviewAnnotation(t *testing.T) {
	findings := runRuleByName(t, "ComposePreviewAnnotationMissing", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.tooling.preview.Preview

@Preview
@Composable
fun FooPreview() { Foo() }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewAnnotationMissing_Negative_NotComposable(t *testing.T) {
	findings := runRuleByName(t, "ComposePreviewAnnotationMissing", `
package test

fun FooPreview() { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewAnnotationMissing_Negative_NameDoesNotEndInPreview(t *testing.T) {
	findings := runRuleByName(t, "ComposePreviewAnnotationMissing", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Foo() { Bar() }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeMutableDefaultArgument_Positive_MutableListOf(t *testing.T) {
	findings := runRuleByName(t, "ComposeMutableDefaultArgument", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Foo(items: MutableList<String> = mutableListOf()) { }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeMutableDefaultArgument_Positive_MutableMapOf(t *testing.T) {
	findings := runRuleByName(t, "ComposeMutableDefaultArgument", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Foo(entries: MutableMap<String, Int> = mutableMapOf()) { }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeMutableDefaultArgument_Negative_EmptyListDefault(t *testing.T) {
	findings := runRuleByName(t, "ComposeMutableDefaultArgument", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Foo(items: List<String> = emptyList()) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeMutableDefaultArgument_Negative_NotComposable(t *testing.T) {
	findings := runRuleByName(t, "ComposeMutableDefaultArgument", `
package test

fun Foo(items: MutableList<String> = mutableListOf()) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeMutableDefaultArgument_Negative_NoDefault(t *testing.T) {
	findings := runRuleByName(t, "ComposeMutableDefaultArgument", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Foo(items: MutableList<String>) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeStringResourceInsideLambda_Positive_OnClick(t *testing.T) {
	findings := runRuleByName(t, "ComposeStringResourceInsideLambda", `
package test
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.res.stringResource

@Composable
fun Example() {
    Button(onClick = {
        Log.d("TAG", stringResource(R.string.click_label))
    }) { Text("Click") }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeStringResourceInsideLambda_Negative_HoistedAbove(t *testing.T) {
	findings := runRuleByName(t, "ComposeStringResourceInsideLambda", `
package test
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.res.stringResource

@Composable
fun Example() {
    val label = stringResource(R.string.click_label)
    Button(onClick = { Log.d("TAG", label) }) { Text("Click") }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeStringResourceInsideLambda_Negative_ContentLambda(t *testing.T) {
	// The trailing-lambda content slot of Button is a @Composable lambda;
	// stringResource() is legal there.
	findings := runRuleByName(t, "ComposeStringResourceInsideLambda", `
package test
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.res.stringResource

@Composable
fun Example() {
    Button(onClick = { }) { Text(stringResource(R.string.click_label)) }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>) {
    val series = remember { buildSeries(dataset) }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeKeyRules_SkipPreviewHelpersAndTestingFakes(t *testing.T) {
	src := `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.tooling.preview.Preview
import androidx.annotation.VisibleForTesting

@Composable
private fun PreviewHelper(dataset: List<Int> = emptyList()) {
    val series = remember { buildSeries(dataset) }
    LaunchedEffect(Unit) { load(dataset) }
}

@Preview
@Composable
fun ChartPreview() {
    PreviewHelper()
}

@VisibleForTesting
@Composable
fun TestingChart(dataset: List<Int>) {
    val series = remember { buildSeries(dataset) }
}

@Composable
private fun SharedHelper(dataset: List<Int>) {
    val series = remember { buildSeries(dataset) }
}

@Preview
@Composable
fun SharedPreview() {
    SharedHelper(emptyList())
}

@Composable
fun Screen() {
    SharedHelper(emptyList())
}
`
	if f := runRuleByName(t, "ComposeRememberWithoutKey", src); len(f) != 1 {
		t.Fatalf("only the helper that production code also calls should report, got %d: %v", len(f), f)
	}
	if f := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", src); len(f) != 0 {
		t.Fatalf("preview helper effect should be skipped, got %d: %v", len(f), f)
	}
}

func TestComposeRememberWithoutKey_Negative_DocumentedFirstCaptureAndFactory(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(target: Target?, presenterFactory: PresenterFactory) {
    // Captured on the first composition only; later targets must not move the list.
    val start = remember { target?.takeUnless { it.isEmpty } }
    val presenter = remember { presenterFactory.create() }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Negative_StateSeeding(t *testing.T) {
	for _, factory := range []string{
		"mutableStateOf(dataset)", "dataset.toMutableStateList()", "mutableIntStateOf(dataset.size)",
		"MutableTransitionState(dataset.isEmpty())", "Animatable(dataset.size.toFloat())",
		"SnapshotStateList<Int>().apply { addAll(dataset) }", "SnapshotStateMap<Int, Int>().apply { putAll(dataset.associateWith { it }) }",
	} {
		findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>) {
    val series = remember { `+factory+` }
}
`)
		if len(findings) != 0 {
			t.Errorf("%s: expected no findings, got %v", factory, findings)
		}
	}
}

// A holder that takes no seed (a no-arg LazyListState) does not excuse another captured parameter, and a call that
// only reads a parameter is not a seed.
func TestComposeRememberWithoutKey_StateHoldersDoNotSuppressOtherCaptures(t *testing.T) {
	for _, calc := range []string{"Holder(LazyListState(), id)", "Holder(dataset)", "Holder(TextFieldState(), dataset.size)"} {
		findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>, id: Int) {
    val holder = remember { `+calc+` }
}
`)
		if len(findings) != 1 {
			t.Errorf("%s: expected the stale capture to be reported, got %v", calc, findings)
		}
	}
}

func TestComposeRememberWithoutKey_Negative_InitialParameterName(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(initialDataset: List<Int>, defaultScale: Int) {
    val series = remember { buildSeries(initialDataset, defaultScale) }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Negative_ResyncsFromParameter(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>) {
    val series = remember { buildSeries(dataset) }
    LaunchedEffect(dataset) { series.reset(dataset) }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Negative_NonComposableFunctionParameter(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.remember

fun build(dataset: List<Int>) {
    val series = remember { buildSeries(dataset) }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Negative_HasKey(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>) {
    val series = remember(dataset) { buildSeries(dataset) }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Negative_NoParamReference(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Counter() {
    val answer = remember { 42 }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Negative_NoEnclosingParam(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Example() {
    val label = remember { "hello" }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

// Oracle resolves `remember` to a non-Compose callable → suppressed.
func TestComposeRememberWithoutKey_OracleSuppressesNonComposeRemember(t *testing.T) {
	findings := runComposeRememberWithCallTarget(t, `
package test
fun Example(userName: String) {
    val cached = remember { "hello " + userName }
}
`, "remember", "com.acme.local.Caching.remember")
	if len(findings) != 0 {
		t.Fatalf("expected oracle to suppress non-Compose remember, got %d: %v", len(findings), findings)
	}
}

// Oracle confirms androidx.compose.runtime.remember → fires.
func TestComposeRememberWithoutKey_OracleConfirmsComposeRemember(t *testing.T) {
	findings := runComposeRememberWithCallTarget(t, `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
@Composable
fun Example(userName: String) {
    val cached = remember { "hello " + userName }
}
`, "remember", "androidx.compose.runtime.remember")
	if len(findings) != 1 {
		t.Fatalf("expected oracle-confirmed Compose remember to fire, got %d: %v", len(findings), findings)
	}
}

// Pins NeedsOracleCallTargets on the rule.
func TestComposeRememberWithoutKey_DeclaresOracleCallTargets(t *testing.T) {
	var rule *api.Rule
	for _, r := range api.Registry {
		if r.ID == "ComposeRememberWithoutKey" {
			rule = r
			break
		}
	}
	if rule == nil {
		t.Fatal("rule not registered")
	}
	if !rule.Needs.Has(api.NeedsOracleCallTargets) {
		t.Errorf("missing NeedsOracleCallTargets: Needs=%b", rule.Needs)
	}
}

func runComposeRememberWithCallTarget(t *testing.T, code string, callText string, target string) []scanner.Finding {
	t.Helper()
	file := parseInline(t, code)
	resolver := typeinfer.NewResolver()
	resolver.IndexFilesParallel([]*scanner.File{file}, 1)
	fake := oracle.NewFakeOracle()
	fake.CallTargets[file.Path] = map[string]string{}
	file.FlatWalkNodes(0, "call_expression", func(idx uint32) {
		txt := strings.TrimSpace(file.FlatNodeText(idx))
		if target != "" && (strings.HasPrefix(txt, callText+" ") || strings.HasPrefix(txt, callText+"(") || strings.HasPrefix(txt, callText+"{")) {
			key := fmt.Sprintf("%d:%d", file.FlatRow(idx)+1, file.FlatCol(idx)+1)
			fake.CallTargets[file.Path][key] = target
		}
	})
	composite := oracle.NewCompositeResolver(fake, resolver)
	for _, r := range api.Registry {
		if r.ID == "ComposeRememberWithoutKey" {
			d := rules.NewDispatcher([]*api.Rule{r}, composite)
			cols := d.Run(file)
			return cols.Findings()
		}
	}
	t.Fatalf("rule not found in registry")
	return nil
}

// A scan of a relative root parses files under relative paths while the
// oracle holds its facts under absolute ones. The call-target gate must still
// find the resolved `remember`: when the lookup missed, the gate read the
// call as unresolved and the rule was silent for every relative scan.
func TestComposeRememberWithoutKey_RelativeScanPathReachesOracleFacts(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	const rel = "Chart.kt"
	code := `package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>) {
    val series = remember { buildSeries(dataset) }
}
`
	if err := os.WriteFile(rel, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := scanner.ParseFile(context.Background(), rel)
	if err != nil {
		t.Fatal(err)
	}
	expressions := map[string]*oracle.ExpressionType{}
	file.FlatWalkNodes(0, "call_expression", func(idx uint32) {
		if !strings.HasPrefix(file.FlatNodeText(idx), "remember") {
			return
		}
		expressions[fmt.Sprintf("%d:%d", file.FlatRow(idx)+1, file.FlatCol(idx)+1)] = &oracle.ExpressionType{
			Type:               "kotlin.collections.List<kotlin.Int>",
			StartByte:          int(file.FlatStartByte(idx)),
			EndByte:            int(file.FlatEndByte(idx)),
			CallTarget:         "androidx.compose.runtime.remember",
			CallTargetResolved: true,
		}
	})
	if len(expressions) != 1 {
		t.Fatalf("expected one remember call, got %d", len(expressions))
	}
	facts, err := oracle.LoadFromData(&oracle.Data{Version: 1, Files: map[string]*oracle.File{
		filepath.Join(dir, rel): {Package: "test", Expressions: expressions},
	}})
	if err != nil {
		t.Fatal(err)
	}
	resolver := typeinfer.NewResolver()
	resolver.IndexFilesParallel([]*scanner.File{file}, 1)
	composite := oracle.NewCompositeResolver(facts, resolver)
	for _, r := range api.Registry {
		if r.ID != "ComposeRememberWithoutKey" {
			continue
		}
		cols := rules.NewDispatcher([]*api.Rule{r}, composite).Run(file)
		findings := cols.Findings()
		if len(findings) != 1 || findings[0].Line != 7 {
			t.Fatalf("expected 1 finding on line 7, got %v", findings)
		}
		return
	}
	t.Fatal("rule not found in registry")
}

func TestComposeRememberWithoutKey_OracleUnresolvedStaysSilent(t *testing.T) {
	findings := runComposeRememberWithCallTarget(t, `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
@Composable
fun Example(userName: String) {
    val cached = remember { "hello " + userName }
}
`, "remember", "")
	if len(findings) != 0 {
		t.Fatalf("expected unresolved oracle to suppress Compose remember, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Positive_Unit(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(userId: String) {
    LaunchedEffect(Unit) {
        fetch(userId)
    }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Positive_True(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(userId: String) {
    LaunchedEffect(true) {
        fetch(userId)
    }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_CallbacksAndSinks(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(onReady: () -> Unit, eventSink: (Event) -> Unit, handler: Handler) {
    LaunchedEffect(Unit) {
        onReady()
        eventSink(Event.Started)
        handler.run()
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_OnceOnlySideEffects(t *testing.T) {
	for name, body := range map[string]string{
		"analytics": "trackScreenView(userId)",
		"guarded":   "if (shouldOpen) { open(userId) }",
		"toast":     "showToast(userId)",
	} {
		findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(userId: String, shouldOpen: Boolean) {
    LaunchedEffect(Unit) {
        `+body+`
    }
}
`)
		if len(findings) != 0 {
			t.Errorf("%s: expected no findings, got %v", name, findings)
		}
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_HostStateAndDocumentedOneShot(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(message: String, host: Host, target: String) {
    LaunchedEffect(Unit) {
        host.showSnackbar(message)
    }
    // Runs once when the screen opens.
    LaunchedEffect(Unit) {
        scrollTo(target)
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Positive_MessageListsAllParameters(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(userId: String, mode: Int) {
    LaunchedEffect(Unit) {
        fetch(userId, mode)
    }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
	if msg := findings[0].Message; !strings.Contains(msg, "userId, mode") {
		t.Fatalf("message should list every parameter: %q", msg)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_MethodReceiverOnly(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(controller: Controller) {
    LaunchedEffect(Unit) {
        controller.start()
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_KeyedCorrectly(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(userId: String) {
    LaunchedEffect(userId) {
        fetch(userId)
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_NoParamReference(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Heartbeat() {
    LaunchedEffect(Unit) {
        tick()
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestUnrememberedMutableStateLegacy_Positive(t *testing.T) {
	findings := runRuleByName(t, "UnrememberedMutableState", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateOf

@Composable
fun Counter() {
    val count = mutableStateOf(0)
    Text(count.value.toString())
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestUnrememberedMutableStateLegacy_Negative_RememberDelegate(t *testing.T) {
	findings := runRuleByName(t, "UnrememberedMutableState", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue

@Composable
fun Counter() {
    var count by remember { mutableStateOf(0) }
    Text(count.toString())
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestUnrememberedMutableStateLegacy_Negative_RememberAssignment(t *testing.T) {
	findings := runRuleByName(t, "UnrememberedMutableState", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember

@Composable
fun Counter() {
    val state = remember { mutableStateOf(0) }
    Text(state.value.toString())
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestUnrememberedMutableStateLegacy_Negative_NotComposable(t *testing.T) {
	findings := runRuleByName(t, "UnrememberedMutableState", `
package test
import androidx.compose.runtime.mutableStateOf

fun Counter() {
    val count = mutableStateOf(0)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeStatefulDefaultParameter_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeStatefulDefaultParameter", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Pane(state: ScrollState = ScrollState(0)) { }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeStatefulDefaultParameter_Positive_FileLocalRememberFactory(t *testing.T) {
	findings := runRuleByName(t, "ComposeStatefulDefaultParameter", `
package test
import androidx.compose.runtime.Composable

class CounterState
@Composable
fun rememberCounterState(): CounterState = CounterState()

@Composable
fun Counter(state: CounterState = CounterState()) { }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeStatefulDefaultParameter_Negative_ValueTypes(t *testing.T) {
	findings := runRuleByName(t, "ComposeStatefulDefaultParameter", `
package test
import androidx.compose.runtime.Composable

@Immutable
data class HeaderStyle(val bold: Boolean = false)

@Composable
fun Card(
    padding: PaddingValues = PaddingValues(),
    shape: Shape = RoundedCornerShape(4.dp),
    insets: WindowInsets = WindowInsets(0),
    style: HeaderStyle = HeaderStyle(),
) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for value types, got %d: %v", len(findings), findings)
	}
}

func TestComposeStatefulDefaultParameter_Negative_RememberHelper(t *testing.T) {
	findings := runRuleByName(t, "ComposeStatefulDefaultParameter", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Counter(state: CounterState = rememberCounterState()) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeStatefulDefaultParameter_Negative_ModifierDefault(t *testing.T) {
	// Modifier as a bare identifier (the companion object) is NOT a call.
	findings := runRuleByName(t, "ComposeStatefulDefaultParameter", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Example(mod: Modifier = Modifier) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeStatefulDefaultParameter_Negative_LowercaseFactory(t *testing.T) {
	// Factory functions start with lowercase, so they are NOT flagged.
	findings := runRuleByName(t, "ComposeStatefulDefaultParameter", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Example(items: List<String> = emptyList()) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeStatefulDefaultParameter_Negative_NotComposable(t *testing.T) {
	findings := runRuleByName(t, "ComposeStatefulDefaultParameter", `
package test

fun Counter(state: CounterState = CounterState()) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewWithBackingState_Positive_HiltViewModel(t *testing.T) {
	findings := runRuleByName(t, "ComposePreviewWithBackingState", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.tooling.preview.Preview
import androidx.hilt.navigation.compose.hiltViewModel

@Preview
@Composable
fun FooPreview() {
    val vm: FooViewModel = hiltViewModel()
    Foo(vm)
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewWithBackingState_Positive_CollectAsState(t *testing.T) {
	findings := runRuleByName(t, "ComposePreviewWithBackingState", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.tooling.preview.Preview

@Preview
@Composable
fun FooPreview() {
    val state by vm.state.collectAsState()
    Foo(state)
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewWithBackingState_Negative_FakeData(t *testing.T) {
	findings := runRuleByName(t, "ComposePreviewWithBackingState", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.tooling.preview.Preview

@Preview
@Composable
fun FooPreview() {
    Foo(FakeFooState())
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposePreviewWithBackingState_Negative_NotPreview(t *testing.T) {
	// Without @Preview, hiltViewModel() is legitimate.
	findings := runRuleByName(t, "ComposePreviewWithBackingState", `
package test
import androidx.compose.runtime.Composable
import androidx.hilt.navigation.compose.hiltViewModel

@Composable
fun RealScreen() {
    val vm: FooViewModel = hiltViewModel()
    Foo(vm)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeDisposableEffectMissingDispose_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeDisposableEffectMissingDispose", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect

@Composable
fun Example(listener: Listener) {
    DisposableEffect(listener) {
        source.addListener(listener)
    }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeDisposableEffectMissingDispose_Negative_HasOnDispose(t *testing.T) {
	findings := runRuleByName(t, "ComposeDisposableEffectMissingDispose", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect

@Composable
fun Example(listener: Listener) {
    DisposableEffect(listener) {
        source.addListener(listener)
        onDispose { source.removeListener(listener) }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeDisposableEffectMissingDispose_Negative_OnlyOnDispose(t *testing.T) {
	findings := runRuleByName(t, "ComposeDisposableEffectMissingDispose", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect

@Composable
fun Example(listener: Listener) {
    DisposableEffect(listener) {
        onDispose { cleanup() }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierPassedThenChained_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierPassedThenChained", `
package test
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Card(modifier: Modifier = Modifier) {
    Box(Modifier.fillMaxSize()) { }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierPassedThenChained_Negative_UsesModifier(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierPassedThenChained", `
package test
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Card(modifier: Modifier = Modifier) {
    Box(modifier.fillMaxSize()) { }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierPassedThenChained_Negative_NoModifierParam(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierPassedThenChained", `
package test
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Card() {
    Box(Modifier.fillMaxSize()) { }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierPassedThenChained_Negative_ModifierPassedPlain(t *testing.T) {
	// If the author passes `modifier` through unchained, the parameter is used.
	findings := runRuleByName(t, "ComposeModifierPassedThenChained", `
package test
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Card(modifier: Modifier = Modifier) {
    Box(modifier) { }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    vm.tracker.seen = true
    Content(vm.state)
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Positive_NonComposeValueMutation(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    vm.tracker.value = true
    Content(vm.state)
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding for non-compose value mutation, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_DocumentedIdempotentAssignment(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    // Idempotent: the same value is written on every recomposition.
    vm.tracker.value = true
    Content(vm.state)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Positive_MessageNamesStateWrite(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    LocalHolder.current.value = vm.id
    Content(vm.state)
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
	if !strings.Contains(findings[0].Message, "state write through a CompositionLocal") {
		t.Fatalf("unexpected message: %q", findings[0].Message)
	}
}

func TestComposeSideEffectInComposition_Negative_UpdateMutableStateValue(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.MutableState

class SwitchPalette {
    fun trackColor(checked: Boolean): Int = 0
    fun knobColor(checked: Boolean): Int = 1
}

private val track: MutableState<Int> = state()
private val knob: MutableState<Int> = state()

@Composable
fun UpdatePalette(palette: SwitchPalette, checked: Boolean) {
    track.value = palette.trackColor(checked)
    knob.value = palette.knobColor(checked)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for Compose MutableState value update helper, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_RememberSaveableMutableStateValue(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable

@Composable
fun SearchBar(query: String) {
    val queryState = rememberSaveable { mutableStateOf<String?>(null) }
    queryState.value = query
    Content(queryState.value)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for rememberSaveable MutableState value update, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_InLaunchedEffect(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Screen(vm: VM) {
    LaunchedEffect(Unit) { vm.tracker.seen = true }
    Content(vm.state)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_PositiveMutableStateEvidenceFromComment(t *testing.T) {
	// A comment that mentions `counter: MutableState<Int>` must NOT
	// satisfy the receiver-evidence check. Before this fix the whole-file
	// substring scan accepted the comment text as evidence and the rule
	// silently dropped a real side-effect.
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(holder: StateHolder) {
    // counter: MutableState<Int> is referenced in this comment only
    val counter = holder.counter
    counter.value = 1
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected side-effect finding even when only a comment fakes MutableState evidence, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_PositiveMutableStateEvidenceFromString(t *testing.T) {
	// A string literal that contains `counter: MutableState<Int>` must
	// not satisfy the receiver-evidence check either.
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(holder: StateHolder) {
    val description = "counter: MutableState<Int>"
    val counter = holder.counter
    counter.value = 1
    println(description)
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected side-effect finding even when only a string fakes MutableState evidence, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_PositiveSynchronizesEvidenceFromComment(t *testing.T) {
	// Same shape for composeAssignmentSynchronizesRememberedObject:
	// a comment mentioning `val obj = remember {` should not pass as
	// evidence that obj was actually remembered.
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(holder: StateHolder) {
    // historical: val obj = remember { Holder() }
    val obj = holder.obj
    obj.field = 1
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected side-effect finding when only a comment fakes remember-evidence, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_InSideEffect(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.SideEffect

@Composable
fun Screen(vm: VM) {
    SideEffect { vm.tracker.seen = true }
    Content(vm.state)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_InRememberInitializer(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Screen(state: State) {
    val output = remember {
        Output().apply {
            enabled = state.enabled
        }
    }
    Content(output)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for remember initializer assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_ModifierCallbackDsl(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.semantics

@Composable
fun Screen(modifier: Modifier = Modifier) {
    var focused = false
    Content(
        modifier = modifier
            .graphicsLayer {
                compositingStrategy = CompositingStrategy.Offscreen
            }
            .onFocusChanged { state -> focused = state.hasFocus }
            .clearAndSetSemantics { contentDescription = "content" }
            .semantics { contentDescription = "content" }
    )
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for modifier callback DSL assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_AndroidViewFactoryAndUpdate(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.viewinterop.AndroidView

@Composable
fun Screen(player: Player) {
    AndroidView(
        factory = { context ->
            PlayerView(context).apply {
                this.player = player
            }
        },
        update = { view ->
            view.player = player
        }
    )
    AndroidView(factory = ::PlayerView) {
        it.player = player
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for AndroidView callback assignments, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_NavArgumentBuilder(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.navigation.NavType
import androidx.navigation.navArgument

@Composable
fun Screen() {
    dialog(
        route = "route/{id}",
        arguments = listOf(navArgument("id") { type = NavType.IntType })
    ) { Content() }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for navArgument builder assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_RxSubscribeAsStateCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rxjava3.subscribeAsState
import androidx.compose.runtime.setValue

@Composable
fun Screen(source: Source) {
    var expanded by remember { mutableStateOf(false) }
    val items by source.events
        .map { event ->
            expanded = event.shouldExpand
            event.items
        }
        .subscribeAsState(initial = emptyList())
    Content(items)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for Rx callback feeding subscribeAsState, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_RememberLauncherCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue

@Composable
fun PermissionsScreen(permissions: Array<String>) {
    var allPermissionsGranted by remember { mutableStateOf(false) }
    val launcher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.RequestMultiplePermissions()
    ) { results ->
        allPermissionsGranted = results.all { it.value }
    }
    Content { launcher.launch(permissions) }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for rememberLauncherForActivityResult callback assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_MutableTransitionTargetState(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Menu(expanded: Boolean) {
    val expandedStates = remember { MutableTransitionState(false) }
    expandedStates.targetState = expanded
    Content(expandedStates.currentState || expandedStates.targetState)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for remembered MutableTransitionState.targetState assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_StateProducerParameterCapture(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State

class PlaylistStateProducer {
    private var lastPlaylistId: PlaylistId? = null
    private var lastSource: PlaylistSource? = null
    private val playlistState: State<PlaylistState> = state()

    @Composable
    fun produce(
        playlistId: PlaylistId,
        source: PlaylistSource,
    ): State<PlaylistState> {
        lastPlaylistId = playlistId
        lastSource = source
        return playlistState
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for state-producer last* parameter capture, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_FreshRememberedStateWrite(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember

@Composable
fun Screen(initial: Int) {
    val count = remember { mutableStateOf(0) }
    count.value = initial
    Content(count.value)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for a write before any read, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Positive_RememberedStateWriteAfterRead(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember

@Composable
fun Screen(initial: Int) {
    val count = remember { mutableStateOf(0) }
    Content(count.value)
    count.value = initial
}
`)
	if len(findings) == 0 {
		t.Fatal("expected a write after a read of the same state to be reported")
	}
}

func TestComposeSideEffectInComposition_Negative_TestAndFakeSources(t *testing.T) {
	const body = `
package test
import androidx.compose.runtime.Composable

class %s {
    var selected = false

    @Composable
    fun Screen(selected: Boolean) {
        this.selected = selected
    }
}
`
	if findings := runRuleByName(t, "ComposeSideEffectInComposition", strings.Replace(body, "%s", "FakePresenter", 1)); len(findings) != 0 {
		t.Fatalf("expected no findings in a Fake class, got %v", findings)
	}
	file := parseInline(t, strings.Replace(body, "%s", "Presenter", 1))
	file.Path = "/repo/features/chat/src/test/kotlin/com/example/Presenter.kt"
	if findings := runRuleByNameOnFile(t, "ComposeSideEffectInComposition", file); len(findings) != 0 {
		t.Fatalf("expected no findings in test sources, got %v", findings)
	}
}

func TestComposeSideEffectInComposition_Negative_MutableTransitionTargetStateSpacing(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Menu(expanded: Boolean) {
    val state = remember(expanded) {
        MutableTransitionState(false)
    }
    state.targetState = expanded
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %v", findings)
	}
}

func TestComposeSideEffectInComposition_Positive_DirectParameterMutation(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

class Presenter {
    var selected = false

    @Composable
    fun Screen(selected: Boolean) {
        this.selected = selected
    }
}
`)
	if len(findings) == 0 {
		t.Fatal("expected direct parameter-to-property mutation to remain reportable")
	}
}

func TestComposeSideEffectInComposition_Negative_RememberStateAssignment(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable

class Presenter {
    private lateinit var lazyListState: LazyListState

    @Composable
    fun Screen() {
        lazyListState = rememberLazyListState()
        Content(lazyListState)
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for remember* state assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_AnimateStateAssignment(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

class TileHolder {
    private var glow: Float = 0f

    @Composable
    fun Tile(transition: Transition<Boolean>) {
        glow = transition.animateFloat(label = "glow") { hovered ->
            if (hovered) 0.8f else 0.1f
        }
        Content(glow)
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for animate* state assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_NamedEventCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    Content(
        onConfirm = {
            vm.tracker.seen = true
        }
    )
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for event callback assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_EventSinkArgument(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

sealed interface Event
data class Search(val query: String) : Event

@Composable
fun Screen() {
    var searchQuery = ""
    Content(
        eventSink = { event ->
            when (event) {
                is Search -> searchQuery = event.query
            }
        }
    )
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for eventSink callback assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_ClickableCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.foundation.clickable
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Screen() {
    var panelOpen = false
    Content(
        modifier = Modifier.clickable {
            panelOpen = !panelOpen
        }
    )
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for clickable callback assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_WhenBranchLocalInitialization(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

sealed interface UiState
object EmptyCart : UiState
object FilledCart : UiState

@Composable
fun Screen(state: UiState) {
    val title: Label
    val message: Label
    when (state) {
        EmptyCart -> {
            title = Label.of("Cart")
            message = Label.of("Nothing here")
        }
        FilledCart -> {
            title = Label.of("Your items")
            message = Label.of("Ready to check out")
        }
    }
    Content(title, message)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for local initialization inside when branches, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LocalTypedEventSink(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

sealed interface Event
data class Search(val query: String) : Event

@Composable
fun Screen() {
    var searchQuery = ""
    val eventSink: (Event) -> Unit = { event ->
        when (event) {
            is Search -> searchQuery = event.query
        }
    }
    Content(eventSink = eventSink)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for typed eventSink callback assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LocalNonComposableCallbackParameter(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    Controls(vm.state, { vm.expanded = true }, updatePosition = { vm.position = it })
}

@Composable
fun Controls(
    state: State,
    setExpanded: (Boolean) -> Unit = {},
    updatePosition: (Float) -> Unit = {}
) {
    Content(state)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for same-file non-composable callback parameter assignments, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LocalConstructorCallbackParameter(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
data class State(val count: Int, val eventSink: (Event) -> Unit)
sealed interface Event
data class Selected(val index: Int) : Event
@Composable fun Screen() {
    var selectedIndex = 0
    returnState(
        State(count = selectedIndex) { event ->
            when (event) {
                is Selected -> selectedIndex = event.index
            }
        }
    )
}
fun returnState(state: State) {}
`)
	if len(findings) != 0 {
		t.Fatalf("expected local constructor callback parameter to be a deferred boundary, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_ProduceRetainedState(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import com.example.retained.produceRetainedState
@Composable fun Screen(repo: Repo) {
    val items by produceRetainedState(initialValue = emptyList<String>()) {
        value = repo.load()
    }
    Content(items)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected produceRetainedState to be a deferred state producer boundary, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_PreviewSetup(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.tooling.preview.Preview

@Preview(showBackground = true)
@Composable
private fun ConfigurationScreenPreviewChecked() {
    val vm: TranscodeTestViewModel = viewModel()
    vm.selectedVideos = listOf(Uri.parse("content://1"), Uri.parse("content://2"))
    vm.forceSequentialQueueProcessing = true
    ConfigureEncodingParameters()
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for @Preview setup assignments, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LayoutPlacementCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.layout

@Composable
fun Viewfinder(modifier: Modifier = Modifier, coordinateTransformer: CoordinateTransformer?) {
    Box(
        modifier.layout { measurable, constraints ->
            val placeable = measurable.measure(constraints)
            layout(placeable.width, placeable.height) {
                placeable.placeWithLayer(0, 0) {
                    coordinateTransformer?.transformMatrix = Matrix()
                    scaleX = 1f
                }
            }
        }
    )
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for deferred layout placement assignments, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LayoutMeasurePolicy(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.Layout

@Composable
fun Row(modifier: Modifier = Modifier, content: @Composable () -> Unit) {
    Layout(modifier = modifier, content = content) { measurables, constraints ->
        val placeables = measurables.map { it.measure(constraints) }
        var width = 0
        var height = 0
        placeables.forEach {
            width += it.width
            height = max(height, it.height)
        }
        layout(width, height) {
            var offset = 0
            placeables.forEach {
                it.placeRelative(offset, 0)
                offset += it.width
            }
        }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for Compose Layout measure policy assignments, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LocalLayoutLookalikeCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

fun Layout(block: () -> Unit) {
    block()
}

@Composable
fun Screen(vm: VM) {
    Layout {
        vm.tracker.seen = true
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for assignments inside local callback lookalike, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_PlaceWithLayerLookalikeCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM, placeable: FakePlaceable) {
    placeable.placeWithLayer {
        vm.tracker.seen = true
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for assignments inside local placeWithLayer callback lookalike, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_NamedContentLambda(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    Column(content = {
        vm.tracker.seen = true
    })
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for composition content lambda assignment, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LocalGraphicsLayerLookalikeCallback(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

fun graphicsLayer(block: () -> Unit) {
    block()
}

@Composable
fun Screen(vm: VM) {
    graphicsLayer {
        vm.tracker.seen = true
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for assignments inside local graphicsLayer callback lookalike, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_LocalComposableLookalike(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test

annotation class Composable

@Composable
fun Screen(vm: VM) {
    vm.tracker.seen = true
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for local Composable annotation lookalike, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_NotComposable(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test

fun Screen(vm: VM) {
    vm.tracker.seen = true
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Positive(t *testing.T) {
	findings := runRuleWithKotlin(t, "ComposeUnstableParameter", "1.9", `
package test
import androidx.compose.runtime.Composable

@Composable
fun UserList(users: List<User>) { }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Negative_StrongSkipping(t *testing.T) {
	const src = `
package test
import androidx.compose.runtime.Composable

@Composable
fun UserList(users: List<User>) { }
`
	for _, version := range []string{"2.0", "2.2", ""} {
		if findings := runRuleWithKotlin(t, "ComposeUnstableParameter", version, src); len(findings) != 0 {
			t.Fatalf("Kotlin %q: expected no findings with strong skipping, got %v", version, findings)
		}
	}
}

func TestComposeUnstableParameter_Negative_NotSkippableRestartable(t *testing.T) {
	for name, decl := range map[string]string{
		"returns a value":   "@Composable\nfun rememberTotal(users: List<User>): Int = users.size",
		"read only":         "@Composable\n@ReadOnlyComposable\nfun Total(users: List<User>) { }",
		"inline":            "@Composable\ninline fun Total(users: List<User>) { }",
		"remember factory":  "@Composable\nfun rememberTotal(users: List<User>) { }",
		"untyped expr body": "@Composable\nfun Total(users: List<User>) = users.size",
	} {
		findings := runRuleWithKotlin(t, "ComposeUnstableParameter", "1.9", "package test\nimport androidx.compose.runtime.Composable\n"+decl+"\n")
		if len(findings) != 0 {
			t.Errorf("%s: expected no findings, got %v", name, findings)
		}
	}
}

func TestComposeUnstableParameter_Positive_ExplicitUnitReturn(t *testing.T) {
	findings := runRuleWithKotlin(t, "ComposeUnstableParameter", "1.9", `
package test
import androidx.compose.runtime.Composable

@Composable
fun UserList(users: List<User>): Unit { }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Negative_ImmutableList(t *testing.T) {
	findings := runRuleByName(t, "ComposeUnstableParameter", `
package test
import androidx.compose.runtime.Composable
import kotlinx.collections.immutable.ImmutableList

@Composable
fun UserList(users: ImmutableList<User>) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Negative_WrappedInStableClass(t *testing.T) {
	findings := runRuleByName(t, "ComposeUnstableParameter", `
package test
import androidx.compose.runtime.Composable

@Composable
fun UserList(users: Users) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Negative_NotComposable(t *testing.T) {
	findings := runRuleByName(t, "ComposeUnstableParameter", `
package test

fun UserList(users: List<User>) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Negative_TestSupportArtifactSource(t *testing.T) {
	file := parseInline(t, `
package test
import androidx.compose.runtime.Composable

@Composable
fun FakeUserList(users: List<User>) { }
`)
	file.Path = "/repo/features/chat/src/test/kotlin/com/example/FakeUserList.kt"
	findings := runRuleByNameOnFile(t, "ComposeUnstableParameter", file)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for test-support source, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Positive_FakeNamedProductionFunction(t *testing.T) {
	findings := runRuleWithKotlin(t, "ComposeUnstableParameter", "1.9", `
package test
import androidx.compose.runtime.Composable

@Composable
fun FakeUserList(users: List<User>) { }
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding for production function, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Negative_PreviewParameter(t *testing.T) {
	findings := runRuleByName(t, "ComposeUnstableParameter", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.ui.tooling.preview.Preview
import androidx.compose.ui.tooling.preview.PreviewParameter

@Preview
@Composable
fun UserListPreview(@PreviewParameter(UserProvider::class) users: List<User>) { }
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for preview parameter, got %d: %v", len(findings), findings)
	}
}

func TestComposeUnstableParameter_Negative_NestedPreviewScaffolding(t *testing.T) {
	findings := runRuleByName(t, "ComposeUnstableParameter", `
package test
import androidx.compose.runtime.Composable

@CustomPreviews
@Composable
fun Preview() {
    val content = object {
        @Composable
        fun Content(users: List<User>) { }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings inside preview scaffolding, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberSaveableNonParcelable_Positive(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberSaveableNonParcelable", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.saveable.rememberSaveable

@Composable
fun Example() {
    val state = rememberSaveable { MyState() }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberSaveableNonParcelable_Negative_PrimitiveInLambda(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberSaveableNonParcelable", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.saveable.rememberSaveable

@Composable
fun Example() {
    val count = rememberSaveable { 0 }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberSaveableNonParcelable_Negative_WithSaver(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberSaveableNonParcelable", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.saveable.rememberSaveable

@Composable
fun Example() {
    val state = rememberSaveable(saver = MyStateSaver) { MyState() }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

const composePainterLoopSource = `
package test
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.Icon
import androidx.compose.runtime.Composable
import androidx.compose.ui.res.painterResource

@Composable
fun Example(rows: List<Row>) {
    LazyColumn {
        items(rows) { row ->
            Icon(painterResource(%s), null)
        }
    }
}
`

func TestComposePainterResourceInLoop_DependsOnItemIsClean(t *testing.T) {
	findings := runRuleByName(t, "ComposePainterResourceInLoop", strings.Replace(composePainterLoopSource, "%s", "row.iconRes", 1))
	if len(findings) != 0 {
		t.Fatalf("a resource that depends on the item cannot be hoisted, got %d: %v", len(findings), findings)
	}
}

func TestComposePainterResourceInLoop_LoopInvariantResourceIsFlagged(t *testing.T) {
	findings := runRuleByName(t, "ComposePainterResourceInLoop", strings.Replace(composePainterLoopSource, "%s", "R.drawable.marker", 1))
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding for a hoistable resource, got %d: %v", len(findings), findings)
	}
}

const composeRememberListSource = `
package test
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.item
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Example(rows: List<Row>) {
    LazyColumn {
        %s
    }
}
`

func TestComposeRememberInList_ReadsItem(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberInList", strings.Replace(composeRememberListSource, "%s",
		"items(rows) { row -> val label = remember { build(row) } }", 1))
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberInList_NotReadingItemOrOutsideItemsIsClean(t *testing.T) {
	for name, body := range map[string]string{
		"independent":  "items(rows) { row -> val label = remember { \"row\" } }",
		"singularItem": "item { val label = remember { build(1) } }",
		"keyed":        "items(rows) { row -> val label = remember(row) { build(row) } }",
	} {
		findings := runRuleByName(t, "ComposeRememberInList", strings.Replace(composeRememberListSource, "%s", body, 1))
		if len(findings) != 0 {
			t.Errorf("%s: expected no findings, got %d: %v", name, len(findings), findings)
		}
	}
}

func TestComposeRememberWithoutKey_Negative_TrackedReadsInDerivedState(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.remember

@Composable
fun Chart(onClick: () -> Int, listState: LazyListState, count: State<Int>) {
    val a = remember { derivedStateOf { onClick() } }
    val b = remember { derivedStateOf { listState.firstVisibleItemIndex > 0 } }
    val c = remember { derivedStateOf { count.value + 1 } }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Positive_ParameterReadOutsideTrackingBlock(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.remember

@Composable
fun Chart(onClick: () -> Int, other: Int) {
    val a = remember { derivedStateOf { onClick() } + other }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding for the plain parameter, got %d: %v", len(findings), findings)
	}
}

func TestComposeDerivedStateMisuse_Negative_ThresholdsOnSameState(t *testing.T) {
	findings := runRuleByName(t, "ComposeDerivedStateMisuse", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.remember

@Composable
fun Header(offset: State<Float>) {
    val moved = remember { derivedStateOf { offset.value != 0f } }
    val past = remember { derivedStateOf { offset.value > 0.5f } }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Negative_TransitionParamAndRememberedMap(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember

@Composable
fun Panel(state: MutableTransitionState<Boolean>, flag: Boolean) {
    state.targetState = flag
    val cache = remember { mutableStateMapOf<Int, String>() }
    cache[1] = "x"
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_DocumentedOneShot(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Screen(name: String, other: String) {
    // One-shot: records the screen the first time it is shown.
    LaunchedEffect(Unit) { screenOpened(name) }
    LaunchedEffect(Unit) { screenOpened(other) }
}
fun screenOpened(s: String) {}
`)
	if len(findings) != 1 {
		t.Fatalf("expected only the undocumented effect, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_Positive_MessageNamesStateMapWrite(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable

@Composable
fun Screen(vm: VM) {
    vm.options[vm.key] = vm.id
    Content(vm.state)
}
`)
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "state map write") {
		t.Fatalf("expected one state map write finding, got %v", findings)
	}
}

func TestComposeSideEffectInComposition_Negative_RetainedMutableTransitionTargetState(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.runtime.Composable

@Composable
fun Sheet(visible: Boolean) {
    val animationState = rememberRetained { MutableTransitionState(visible) }
    animationState.targetState = visible
    Content(animationState.isIdle)
}

@Composable
fun Plain(visible: Boolean) {
    val state = MutableTransitionState(visible)
    state.targetState = visible
    Content(state.isIdle)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for MutableTransitionState built by a remember-family call, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Positive_MessageListsReceiverParameters(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(items: List<String>, window: Window, state: Holder) {
    LaunchedEffect(Unit) {
        window.loadMore(items)
        state.version.toString()
    }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
	if msg := findings[0].Message; !strings.Contains(msg, "window, items, state") || !strings.Contains(msg, "LaunchedEffect(window, items, state)") {
		t.Fatalf("message should list receiver and property-access parameters in source order: %q", msg)
	}
}

func TestComposeLaunchedEffectWithoutKeys_Negative_ReceiverParameterWithDocumentedOneShot(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Example(items: List<String>, window: Window) {
    // One-shot: runs once on first composition.
    LaunchedEffect(Unit) {
        window.loadMore(items)
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Exemptions_KeyBlockFallbackWrapperNavigator(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test

import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.movableContentOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState

interface Navigator

fun use(x: Any?) {}

@Composable
fun KeyedByBlock(id: Int) {
    key(id) {
        val v = remember { id + 1 }
        use(v)
    }
}

@Composable
fun FallbackArm(token: String?) {
    val v = if (token != null) remember(token) { token.length } else remember { token.hashCode() }
    use(v)
}

@Composable
fun MovableWrapper(content: @Composable () -> Unit) {
    val movable = remember { movableContentOf { content() } }
    use(movable)
}

@Composable
fun UpdatedWrapper(callback: () -> Unit) {
    val state = remember { rememberUpdatedState(callback) }
    use(state)
}

@Composable
fun NavigatorCapture(navigator: Navigator) {
    val v = remember { navigator.toString() }
    use(v)
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_StillReportsUncoveredParam(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test

import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.movableContentOf
import androidx.compose.runtime.remember

fun use(x: Any?) {}

@Composable
fun PartlyKeyed(id: Int, label: String) {
    key(id) {
        val v = remember { id + label.length }
        use(v)
    }
}

@Composable
fun MovableAndData(content: @Composable () -> Unit, size: Int) {
    val movable = remember { movableContentOf { content() }.also { use(size) } }
    use(movable)
}
`)
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings, got %d: %v", len(findings), findings)
	}
	for _, f := range findings {
		if strings.Contains(f.Message, "content") || strings.Contains(f.Message, "id") && !strings.Contains(f.Message, "label") {
			t.Fatalf("message should not suggest covered or wrapped params: %s", f.Message)
		}
	}
}

func TestComposeRememberWithoutKey_Negative_InvokeOnlyFactoryLambda(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(create: () -> Holder, build: (Int) -> Holder, nullable: (() -> Holder)?) {
    val a = remember { Holder(create()) }
    val b = remember { build(1) }
    val c = remember { create.invoke() }
}
`)
	if len(findings) != 0 {
		t.Fatalf("an invoke-only factory lambda is a one-shot initializer, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_Positive_FactoryLambdaWithDataOrEagerUse(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(create: () -> Holder, items: List<Int>, other: () -> Int, nav: Nav) {
    val a = remember { Holder(create(), items) }
    val b = remember { register(other) }
    val c = remember { Holder(getter = { nav.toolbar }) }
}
`)
	if len(findings) != 3 {
		t.Fatalf("data parameters, escaping lambdas and deferred reads of data stay reported, got %d: %v", len(findings), findings)
	}
	for _, f := range findings {
		if strings.Contains(f.Message, "create") {
			t.Fatalf("the invoke-only lambda must not appear in the key list: %q", f.Message)
		}
	}
}

func TestComposeRememberWithoutKey_NamesLocalsDerivedFromParameters(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>, scale: Int) {
    val total = dataset.size
    val series = remember { buildSeries(total, scale) }
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
	if msg := findings[0].Message; !strings.Contains(msg, "total, scale") || !strings.Contains(msg, "remember(total, scale)") {
		t.Fatalf("message should name the derived local and the parameter, got %q", msg)
	}
}

func TestComposeRememberWithoutKey_FlagsLocalDerivedFromParameterAlone(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>) {
    val first = dataset.first()
    val doubled = first * 2
    val series = remember { buildSeries(doubled) }
}
`)
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "doubled") {
		t.Fatalf("expected 1 finding naming doubled, got %v", findings)
	}
}

func TestComposeRememberWithoutKey_IgnoresLocalsHoldingRememberedState(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>) {
    val holder = remember(dataset) { mutableStateOf(dataset) }
    val view = remember { holder.value }
    val plain = 5
    val other = remember { plain }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_SiblingRemembersAreBothFlagged(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Chart(dataset: List<Int>, scale: Int) {
    val a = remember { buildSeries(dataset) }
    val b = remember { buildAxis(scale) }
}
`)
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_ResyncsThroughRememberedValue(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Row(scope: Scope, index: Int, label: String, colors: Colors) {
    val target = remember { DragState(scope, index) }.also { it.index = index }
    val applied = remember { Holder(label) }.apply { this.label = label }
    val palette = remember { colors.copy() }
    palette.updateColors(colors)
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected only the drag state to be reported, got %d: %v", len(findings), findings)
	}
	if msg := findings[0].Message; !strings.Contains(msg, "parameter scope ") || strings.Contains(msg, "index") {
		t.Fatalf("the re-synced index must leave the key list, got %q", msg)
	}
}

func TestComposeRememberWithoutKey_ResyncMustWriteTheRememberedObject(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

var lastSeen = 0

@Composable
fun Outer(input: Int) {
    val holder = remember { Holder(input) }.also { lastSeen = input }
}

@Composable
fun Quoted(input: Int) {
    val holder = remember { Holder(input) }.also { it.note = "input" /* input */ }
}

@Composable
fun Local(input: Int) {
    var seen = 0
    val holder = remember { Holder(input) }.apply { seen = input }
}

@Composable
fun Named(input: Int) {
    val holder = remember { Holder(input) }.also { h -> h.value = input }
}

@Composable
fun Member(input: Int) {
    val holder = remember { Holder(input) }.apply { value = input }
}

@Composable
fun Setter(input: Int) {
    val holder = remember { Holder(input) }
    holder.setLevel(0) // input
}
`)
	var lines []int
	for _, f := range findings {
		lines = append(lines, f.Line)
	}
	if want := []int{10, 15, 21, 36}; !slices.Equal(lines, want) {
		t.Fatalf("expected the writes that miss the remembered object on lines %v, got %v", want, lines)
	}
}

func TestComposeRememberWithoutKey_RememberedValueUseIsNotResync(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Row(locale: Locale, index: Int, other: Int) {
    val formatter = remember { Formatter(locale) }
    use(formatter.format(locale))
    val holder = remember { Holder(index) }.also { use(it, index) }
    val copy = remember { Holder(other) }
    holder.updateIndex(other)
}
`)
	if len(findings) != 3 {
		t.Fatalf("a read, a non-assignment and another variable's update are not re-syncs, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_RememberedHolderReadOnlyInCallbacks(t *testing.T) {
	skipped := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.mutableStateOf

@Composable
fun Screen(input: Int) {
    val holder = remember { mutableStateOf(0) }
    Button(onClick = { println(holder.value) })
    holder.value = input
}
`)
	if len(skipped) != 0 {
		t.Fatalf("expected no findings when the holder is only read in a callback, got %d: %v", len(skipped), skipped)
	}
	reported := runRuleByName(t, "ComposeSideEffectInComposition", `
package test
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.mutableStateOf

@Composable
fun Screen(input: Int) {
    val holder = remember { mutableStateOf(0) }
    Text("${holder.value}")
    Label(holder.value)
    holder.value = input
}
`)
	if len(reported) != 1 {
		t.Fatalf("expected 1 finding when the holder is read during composition, got %d: %v", len(reported), reported)
	}
}

func TestComposeSideEffectInComposition_PlainLocalWritesAreNotSideEffects(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test

import androidx.compose.runtime.Composable

@Composable
fun Screen(items: List<Int>) {
    var count = 0
    count = 1
    val cache = mutableMapOf<String, Int>()
    cache["a"] = 1
    Text("$count")
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeSideEffectInComposition_PropertyWriteStillFlagged(t *testing.T) {
	findings := runRuleByName(t, "ComposeSideEffectInComposition", `
package test

import androidx.compose.runtime.Composable

@Composable
fun Screen(holder: Holder) {
    val count = 0
    holder.count = count
    Text("$count")
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeLaunchedEffectWithoutKeys_LocalShadowsParameter(t *testing.T) {
	findings := runRuleByName(t, "ComposeLaunchedEffectWithoutKeys", `
package test

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

@Composable
fun Screen(key: Int, items: List<Int>) {
    LaunchedEffect(Unit) {
        val key = 1
        println(key)
    }
    LaunchedEffect(Unit) {
        items.size
        items.forEach { key -> println(key) }
    }
}
`)
	// Only the second effect reads a real parameter (items.size).
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestComposeRememberWithoutKey_LambdaParameterShadowsParameter(t *testing.T) {
	findings := runRuleByName(t, "ComposeRememberWithoutKey", `
package test

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

@Composable
fun Screen(name: String) {
    val upper = remember { listOf("a").map { name -> name.uppercase() } }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeDisposableEffectMissingDispose_ReturnLabeledOnDispose(t *testing.T) {
	findings := runRuleByName(t, "ComposeDisposableEffectMissingDispose", `
package test

import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect

@Composable
fun Screen() {
    DisposableEffect(Unit) {
        val x = 1
        return@DisposableEffect onDispose { }
    }
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d: %v", len(findings), findings)
	}
}

func TestComposeModifierBackgroundAfterClip_BackgroundWithShapeNotFlagged(t *testing.T) {
	findings := runRuleByName(t, "ComposeModifierBackgroundAfterClip", `
package test

import androidx.compose.runtime.Composable

@Composable
fun Screen() {
    Box(Modifier.background(Color.Red, CircleShape).clip(CircleShape))
    Box(Modifier.background(Color.Red).clip(CircleShape))
}
`)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %v", len(findings), findings)
	}
}

func TestUnrememberedMutableStateLegacy_CallbackAndFactoryVariants(t *testing.T) {
	findings := runRuleByName(t, "UnrememberedMutableState", `
package test

import androidx.compose.material3.Button
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf

@Composable
fun Screen() {
    Button(onClick = { val a = mutableStateOf(1) }) {}
    LaunchedEffect(Unit) { val b = mutableStateOf(2) }
    val c = mutableIntStateOf(0)
    val d = mutableStateListOf<Int>()
}
`)
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings (c, d), got %d: %v", len(findings), findings)
	}
}

// Without the runtime imports the factories are unresolved, so Lint (and the port) report nothing.
func TestUnrememberedMutableStateLegacy_UnresolvedFactories(t *testing.T) {
	findings := runRuleByName(t, "UnrememberedMutableState", `
package test

import androidx.compose.runtime.Composable

@Composable
fun Screen() {
    val c = mutableIntStateOf(0)
    val d = mutableStateListOf<Int>()
}
`)
	if len(findings) != 0 {
		t.Fatalf("expected no findings for unresolved factories, got %d: %v", len(findings), findings)
	}
}
