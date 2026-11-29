package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *UseKtxRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UseKtx", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Only Lint's method extensions are ported: Uri.parse, TextUtils, HtmlCompat, Bitmap, BitmapDrawable / ColorDrawable, Color, Navigation.findNavController, size() / getChildCount() comparisons and reads, indexOfChild / indexOfValue comparisons, visibility comparisons, Range.intersect, Menu.getItem and Bitmap.getPixel / setPixel, in Kotlin. Lint's block extensions (SharedPreferences.edit { }, withStyledAttributes, SQLiteDatabase.transaction, Canvas.withSave and the like) are not reported yet. No autofix is offered.",
			"The library check reads the dependencies declared anywhere in the project, all modules together: androidx.core:core-ktx, or one that brings it onto the compile classpath (activity, fragment, appcompat, material, lifecycle-viewmodel-savedstate, navigation), and a navigation runtime artifact for findNavController. Lint looks the extension class up on each module's resolved classpath, so in a multi-module project a module without core-ktx is reported when another module declares it (Lint does not report it, #2108), and a library that brings core-ktx some other way goes unseen.",
			"The argument that becomes the receiver must be proven non-null from source: a literal or template, `!!`, `as T`, an elvis with a non-null or jumping right side, requireNotNull / checkNotNull, toString() or a string stdlib call on a non-null receiver, a concatenation, or a same-file parameter, property or local declared or initialized non-null or smart-cast by a null check. Lint also reads Java nullability annotations and constants (`context.getString(id)`, `Intent.ACTION_VIEW`); krit does not report those calls.",
			"The receiver of a member call must be proven to be the declaring class or a subtype: its declared type, the enclosing class, or the receiver of an apply / run / with lambda. Color.red / green / blue / alpha need a Long argument (a literal or a name declared Long), five-argument createBitmap a Bitmap.Config third argument, and BitmapDrawable(res, x) a second argument declared Bitmap; others go unreported.",
		}}
}
