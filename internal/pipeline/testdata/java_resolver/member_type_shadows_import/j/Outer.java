package j;

import android.content.Context;
import android.widget.ImageView;
import k.A;

public class Outer {
  public static class A extends ImageView {
    public A(Context c) { super(c); }
  }

  // A is the member type Outer.A, an ImageView, not the imported k.A.
  public static class B extends A {
    public B(Context c) { super(c); }
  }
}
